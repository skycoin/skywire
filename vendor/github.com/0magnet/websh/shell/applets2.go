package shell

// Second wave of applets: text tools, hashing and filesystem
// inspection. All written against afero like the first wave.

import (
	"context"
	// #nosec G501 -- md5sum(1) is being implemented here. The digest is the
	// command's output, not a security control; a stronger hash would make
	// the applet produce wrong answers.
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"os"
	slashpath "path"
	"strconv"
	"strings"

	"github.com/0magnet/afero"
	"mvdan.cc/sh/v3/interp"
)

func init() {
	appletsRegisterPlatform()
	applets["find"] = applet{"walk directories (-name pattern, -type f|d)", textApplet("find", commandFind)}
	applets["cut"] = applet{"select fields (-d delim -f list) or chars (-c list)", runCut}
	applets["tr"] = applet{"translate characters (tr a-z A-Z; -d set deletes)", textApplet("tr", commandTranslate)}
	applets["sed"] = applet{"stream editor (-n -e -E -i -s; s p d q n = y a i c { } ...)", runSed}
	applets["xargs"] = applet{"build command lines from stdin", textApplet("xargs", commandArguments)}
	applets["tac"] = applet{"reverse lines", runTac}
	applets["nl"] = applet{"number lines", runNl}
	applets["du"] = applet{"disk usage (-s summary)", runDu}
	applets["stat"] = applet{"file status", runStat}
	applets["chmod"] = applet{"change file mode (octal)", runChmod}
	applets["md5sum"] = applet{"MD5 digests", hashApplet("md5sum")}
	applets["sha256sum"] = applet{"SHA256 digests", hashApplet("sha256sum")}
	applets["base64"] = applet{"base64 encode (-d decode)", runBase64}
	applets["xxd"] = applet{"hex dump", runXxd}
}

// parseFieldList parses "1,3-5" into a selector.
func parseFieldList(spec string) func(int) bool {
	type rng struct{ lo, hi int }
	var ranges []rng
	for _, part := range strings.Split(spec, ",") {
		if lo, hi, ok := strings.Cut(part, "-"); ok {
			// open ends: "-5" means 1-5, "6-" means 6 to the end
			l, err1 := strconv.Atoi(lo)
			if lo == "" {
				l, err1 = 1, nil
			}
			h, err2 := strconv.Atoi(hi)
			if hi == "" {
				h, err2 = int(^uint(0)>>1), nil
			}
			if err1 == nil && err2 == nil {
				ranges = append(ranges, rng{l, h})
			}
		} else if v, err := strconv.Atoi(part); err == nil {
			ranges = append(ranges, rng{v, v})
		}
	}
	return func(n int) bool {
		for _, r := range ranges {
			if n >= r.lo && n <= r.hi {
				return true
			}
		}
		return false
	}
}

func runCut(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	delim := "\t"
	fieldSpec, charSpec := "", ""
	var files []string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-d" && i+1 < len(args):
			i++
			delim = args[i]
		case strings.HasPrefix(args[i], "-d") && len(args[i]) > 2:
			delim = args[i][2:]
		case args[i] == "-f" && i+1 < len(args):
			i++
			fieldSpec = args[i]
		case strings.HasPrefix(args[i], "-f") && len(args[i]) > 2:
			fieldSpec = args[i][2:]
		case args[i] == "-c" && i+1 < len(args):
			i++
			charSpec = args[i]
		case strings.HasPrefix(args[i], "-c") && len(args[i]) > 2:
			charSpec = args[i][2:]
		default:
			files = append(files, args[i])
		}
	}
	if fieldSpec == "" && charSpec == "" {
		fprintln(hc.Stderr, "cut: specify -f or -c")
		return 1
	}
	lines, err := readLines(s, hc, files)
	if err != nil {
		return fail(hc, "cut", err)
	}
	if charSpec != "" {
		want := parseFieldList(charSpec)
		for _, l := range lines {
			var b strings.Builder
			for i, r := range []rune(l) {
				if want(i + 1) {
					b.WriteRune(r)
				}
			}
			fprintln(hc.Stdout, b.String())
		}
		return 0
	}
	want := parseFieldList(fieldSpec)
	for _, l := range lines {
		if !strings.Contains(l, delim) {
			fprintln(hc.Stdout, l)
			continue
		}
		parts := strings.Split(l, delim)
		var out []string
		for i, p := range parts {
			if want(i + 1) {
				out = append(out, p)
			}
		}
		fprintln(hc.Stdout, strings.Join(out, delim))
	}
	return 0
}

func runTac(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	_, rest := parseFlags(args)
	lines, err := readLines(s, hc, rest)
	if err != nil {
		return fail(hc, "tac", err)
	}
	for i := len(lines) - 1; i >= 0; i-- {
		fprintln(hc.Stdout, lines[i])
	}
	return 0
}

func runNl(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	_, rest := parseFlags(args)
	lines, err := readLines(s, hc, rest)
	if err != nil {
		return fail(hc, "nl", err)
	}
	for i, l := range lines {
		fprintf(hc.Stdout, "%6d\t%s\n", i+1, l)
	}
	return 0
}

func runDu(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	flags, rest := parseFlags(args)
	root := "."
	if len(rest) > 0 {
		root = rest[0]
	}
	base := resolveArg(hc, root)
	info, err := s.FS.Stat(base)
	if err != nil {
		return fail(hc, "du", err)
	}
	var dirs []string
	dirTotals := map[string]int64{}
	var grand int64
	var walk func(dir, shown string)
	walk = func(dir, shown string) {
		dirs = append(dirs, shown)
		infos, err := afero.ReadDir(s.FS, dir)
		if err != nil {
			return
		}
		for _, fi := range infos {
			child := slashpath.Join(shown, fi.Name())
			if fi.IsDir() {
				walk(slashpath.Join(dir, fi.Name()), child)
				continue
			}
			dirTotals[shown] += fi.Size()
			grand += fi.Size()
		}
	}
	if info.IsDir() {
		walk(base, root)
	} else {
		dirs = append(dirs, root)
		dirTotals[root], grand = info.Size(), info.Size()
	}
	if flags['s'] {
		fprintf(hc.Stdout, "%d\t%s\n", grand, root)
		return 0
	}
	for _, dir := range dirs {
		fprintf(hc.Stdout, "%d\t%s\n", dirTotals[dir], dir)
	}
	return 0
}

func runStat(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	_, rest := parseFlags(args)
	if len(rest) == 0 {
		fprintln(hc.Stderr, "stat: missing operand")
		return 1
	}
	code := 0
	for _, arg := range rest {
		info, err := s.FS.Stat(resolveArg(hc, arg))
		if err != nil {
			code = fail(hc, "stat", err)
			continue
		}
		kind := "regular file"
		if info.IsDir() {
			kind = "directory"
		}
		fprintf(hc.Stdout, "  File: %s\n  Size: %d\t%s\n  Mode: %s\nModify: %s\n",
			arg, info.Size(), kind, info.Mode(), info.ModTime().Format("2006-01-02 15:04:05"))
	}
	return code
}

func runChmod(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	_, rest := parseFlags(args)
	if len(rest) < 2 {
		fprintln(hc.Stderr, "usage: chmod octal-mode file...")
		return 1
	}
	mode, err := strconv.ParseUint(rest[0], 8, 32)
	if err != nil {
		return fail(hc, "chmod", err)
	}
	for _, arg := range rest[1:] {
		if err := s.FS.Chmod(resolveArg(hc, arg), os.FileMode(mode)); err != nil {
			return fail(hc, "chmod", err)
		}
	}
	return 0
}

func hashApplet(name string) func(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	return func(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
		_, rest := parseFlags(args)
		digest := func(data []byte) string {
			if name == "md5sum" {
				sum := md5.Sum(data) // #nosec G401 -- see the crypto/md5 import comment
				return hex.EncodeToString(sum[:])
			}
			sum := sha256.Sum256(data)
			return hex.EncodeToString(sum[:])
		}
		if len(rest) == 0 {
			data, err := io.ReadAll(hc.Stdin)
			if err != nil {
				return fail(hc, name, err)
			}
			fprintf(hc.Stdout, "%s  -\n", digest(data))
			return 0
		}
		code := 0
		for _, arg := range rest {
			data, err := afero.ReadFile(s.FS, resolveArg(hc, arg))
			if err != nil {
				code = fail(hc, name, err)
				continue
			}
			fprintf(hc.Stdout, "%s  %s\n", digest(data), arg)
		}
		return code
	}
}

func runBase64(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	flags, rest := parseFlags(args)
	var data []byte
	var err error
	if len(rest) == 0 {
		data, err = io.ReadAll(hc.Stdin)
	} else {
		data, err = afero.ReadFile(s.FS, resolveArg(hc, rest[0]))
	}
	if err != nil {
		return fail(hc, "base64", err)
	}
	if flags['d'] {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
		if err != nil {
			return fail(hc, "base64", err)
		}
		write(hc.Stdout, decoded)
		return 0
	}
	fprintln(hc.Stdout, base64.StdEncoding.EncodeToString(data))
	return 0
}

func runXxd(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	_, rest := parseFlags(args)
	var data []byte
	var err error
	if len(rest) == 0 {
		data, err = io.ReadAll(hc.Stdin)
	} else {
		data, err = afero.ReadFile(s.FS, resolveArg(hc, rest[0]))
	}
	if err != nil {
		return fail(hc, "xxd", err)
	}
	for off := 0; off < len(data); off += 16 {
		end := off + 16
		if end > len(data) {
			end = len(data)
		}
		chunk := data[off:end]
		var hexPart strings.Builder
		for i := 0; i < 16; i++ {
			if i < len(chunk) {
				fprintf(&hexPart, "%02x", chunk[i])
			} else {
				hexPart.WriteString("  ")
			}
			if i%2 == 1 {
				hexPart.WriteString(" ")
			}
		}
		var ascii strings.Builder
		for _, b := range chunk {
			if b >= 32 && b < 127 {
				ascii.WriteByte(b)
			} else {
				ascii.WriteByte('.')
			}
		}
		fprintf(hc.Stdout, "%08x: %s %s\n", off, hexPart.String(), ascii.String())
	}
	return 0
}
