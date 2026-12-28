// Package skyenvfile pkg/skywireconfig/skyenvfile/skyenvfile.go c1-com-env
//
// Update applies a list of key/value edits to a bash-style env file
// (e.g. /etc/skywire.conf). For each edit:
//
//   - If a line `KEY=...` exists (commented `#KEY=...` or not), it is
//     replaced with the new `KEY=value` form, uncommented.
//   - If no such line exists, the edit is appended at the end of the
//     file under a "set by skywire autoconfig" header.
//
// Other lines (comments, unrelated settings, formatting) are preserved
// verbatim. Write is atomic: temp file + fsync + rename.
//
// `skywire autoconfig` is the main writer; the visor also uses it to keep
// a runtime change (a paired hypervisor) in skywire.conf, because the
// json config is a derived artifact that the next autoconfig run
// rebuilds from this file.
package skyenvfile

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// DefaultPath returns the canonical SKYENV file location for the host
// OS. Linux uses /etc/skywire.conf (FHS); Windows uses
// %ProgramData%\Skywire\skywire.conf (the equivalent system-wide
// configuration path — picked up by an elevated Notepad or the
// %ProgramData% environment variable). Anything else falls back to the
// Linux path so darwin / freebsd builds keep their previous behavior;
// they're not formally supported here but shouldn't regress. An Android app
// cannot write /etc, so there it is in the app's own config directory.
func DefaultPath() string {
	if runtime.GOOS == "android" {
		if dir, err := os.UserConfigDir(); err == nil {
			return filepath.Join(dir, "skywire.conf")
		}
	}
	if runtime.GOOS == "windows" {
		if pd := os.Getenv("ProgramData"); pd != "" {
			return filepath.Join(pd, "Skywire", "skywire.conf")
		}
		return `C:\ProgramData\Skywire\skywire.conf`
	}
	return "/etc/skywire.conf"
}

// Edit is one key/value update applied to a skyenv file.
// Value should already be formatted in the bash syntax expected for
// that key — single-quoted strings, bare booleans/ints, or
// '(...)'-wrapped arrays. See FormatBool / FormatString /
// FormatBashArray helpers below.
type Edit struct {
	Key   string // bash variable name (e.g. "HYPERVISORPKS")
	Value string // RHS, including quoting / array parens / value
	Raw   string // the value as the flag gave it: bool text, string, number, or comma-separated list
	// Unset comments out every active KEY= line instead, so config gen
	// falls back to its default. Value and Raw are ignored.
	Unset bool
}

// secretKeys are the settings other users of the machine must not read. Writing one takes
// the file's rights for them away.
var secretKeys = map[string]bool{"SK": true, "DMSGWEBSK": true, "VPNROUTERPASSPHRASE": true}

// Update applies the edits to the file at path. The file
// must already exist — `skywire autoconfig` always installs the
// template via the package, so this is a safe assumption for the
// operator-facing flow. Returns an error if the file is missing or
// the atomic rename fails.
//
// If two edits target the same key, the LATER one wins (mirrors the
// bash semantics of sequential assignment).
func Update(path string, edits []Edit) error {
	if len(edits) == 0 {
		return nil
	}
	if path == "" {
		return fmt.Errorf("Update: empty path")
	}

	// De-dupe + last-write-wins, preserving insertion order for the
	// append-tail case. Map provides constant-time lookup during the
	// scan; slice holds order for the eventual append.
	desired := make(map[string]string, len(edits))
	unset := make(map[string]bool, len(edits))
	ordered := make([]string, 0, len(edits))
	for _, e := range edits {
		if _, ok := desired[e.Key]; !ok {
			ordered = append(ordered, e.Key)
		}
		desired[e.Key] = e.Value
		unset[e.Key] = e.Unset
	}

	src, err := os.Open(path) //nolint:gosec
	if err != nil {
		return fmt.Errorf("Update: open %s: %w", path, err)
	}
	defer src.Close() //nolint:errcheck

	matched := make(map[string]bool, len(desired))
	out := make([]string, 0, 256)

	scanner := bufio.NewScanner(src)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20) // tolerate long lines
	for scanner.Scan() {
		line := scanner.Text()
		if k := LineKey(line); k != "" {
			if v, ok := desired[k]; ok {
				matched[k] = true
				if unset[k] {
					if !strings.HasPrefix(strings.TrimSpace(line), "#") {
						line = "#" + line
					}
					out = append(out, line)
					continue
				}
				out = append(out, k+"="+v)
				continue
			}
		}
		out = append(out, line)
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("Update: scan %s: %w", path, err)
	}
	// Close the source before the rename below: Windows refuses to replace a
	// file that is still open (the deferred Close alone left autoconfig and
	// the visor unable to write skywire.conf there).
	_ = src.Close() //nolint:errcheck

	// Append any keys we never matched. Tag the block so operators
	// scanning the file later can tell autoconfig wrote it.
	var appended []string
	for _, k := range ordered {
		if !matched[k] && !unset[k] {
			appended = append(appended, k+"="+desired[k])
		}
	}
	if len(appended) > 0 {
		// Trim a trailing empty line on the existing file so the
		// header block stays visually attached without a double blank.
		for len(out) > 0 && out[len(out)-1] == "" {
			out = out[:len(out)-1]
		}
		out = append(out,
			"",
			"### Added by `skywire autoconfig` ######################################",
		)
		out = append(out, appended...)
	}

	// Atomic write: temp file in the same dir, fsync, rename. Same-dir
	// is required so the rename is on the same filesystem.
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".skywire.conf.tmp-")
	if err != nil {
		return fmt.Errorf("Update: tempfile: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) } //nolint:errcheck
	w := bufio.NewWriter(tmp)
	for _, line := range out {
		if _, err := w.WriteString(line); err != nil {
			_ = tmp.Close() //nolint:errcheck,gosec
			cleanup()
			return fmt.Errorf("Update: write: %w", err)
		}
		if _, err := w.WriteString("\n"); err != nil {
			_ = tmp.Close() //nolint:errcheck,gosec
			cleanup()
			return fmt.Errorf("Update: write: %w", err)
		}
	}
	if err := w.Flush(); err != nil {
		_ = tmp.Close() //nolint:errcheck,gosec
		cleanup()
		return fmt.Errorf("Update: flush: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close() //nolint:errcheck,gosec
		cleanup()
		return fmt.Errorf("Update: sync: %w", err)
	}
	// Preserve original mode if possible; otherwise default to 0644
	// (autoconfig usually runs as root via systemd, and the file is
	// world-readable by design — operators view it without sudo).
	mode := os.FileMode(0644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	for _, e := range edits {
		if secretKeys[e.Key] && !e.Unset && e.Raw != "" {
			mode &^= 0o007
		}
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close() //nolint:errcheck,gosec
		cleanup()
		return fmt.Errorf("Update: chmod: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("Update: close: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("Update: rename: %w", err)
	}
	return nil
}

// keyRE matches `KEY=` or `#KEY=` (with optional leading
// whitespace and optional space between `#` and the key). Captures the
// key name. Anchored at line start.
//
// Conservative on the LHS: only matches the bash-conventional shape
// (UPPER_CASE plus underscore + digits). Mixed-case `key=value` lines,
// rare in skywire.conf, are left untouched — autoconfig will append
// them as new lines instead of trying to replace.
var keyRE = regexp.MustCompile(`^\s*#?\s*\$?([A-Z_][A-Z0-9_]*)=`)

// LineKey returns the bash variable name from a line that looks
// like `KEY=value` or `#KEY=value`, or empty if the line isn't a
// recognizable variable assignment.
func LineKey(line string) string {
	m := keyRE.FindStringSubmatch(line)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// FormatBool returns the bash-literal form for a boolean knob:
// "true" or "false". Bash treats both as bare words; the visor's
// scriptExecBool unwraps either to a Go bool.
func FormatBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// FormatString returns the bash-literal form for a string knob.
// Single-quoted with `'` escaped via `'\”`. Operators read these
// values verbatim; we don't try to be clever about it.
func FormatString(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// FormatBashArray returns the `('a' 'b' 'c')` form expected by
// HYPERVISORPKS / DMSGPTYPKS / etc. Input is split on commas; each
// element is trimmed and single-quoted. Empty input produces `(”)`
// to match the template's default-empty representation.
func FormatBashArray(csv string) string {
	parts := strings.Split(csv, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, "'"+strings.ReplaceAll(p, "'", `'\''`)+"'")
	}
	if len(out) == 0 {
		return "('')"
	}
	return "(" + strings.Join(out, " ") + ")"
}

// FormatInt returns the bash-literal form for an int knob.
func FormatInt(i int) string { return fmt.Sprintf("%d", i) }
