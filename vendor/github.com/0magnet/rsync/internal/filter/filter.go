// Package filter implements the filter rules of rsync: --exclude, --include,
// --exclude-from, --include-from and the parts of --filter that are the same.
package filter

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/0magnet/rsync/internal/rsyncwire"
)

// List holds rules in order. The first rule that matches a name decides.
type List struct {
	rules []rule
}

type rule struct {
	include  bool
	dirOnly  bool
	contents *regexp.Regexp // what is below the directory, for a pattern with /***
	name     *regexp.Regexp
}

// Normalize turns a rule as given to --filter into the form that every rsync
// protocol understands: "- PATTERN", "+ PATTERN" or "!".
func Normalize(line string) (string, error) {
	line = strings.TrimLeft(line, " ")
	if line == "!" || line == "clear" {
		return "!", nil
	}
	name, pattern, found := strings.Cut(line, " ")
	if !found {
		name, pattern, _ = strings.Cut(line, "_")
	}
	if pattern != "" {
		switch name {
		case "-", "exclude":
			return "- " + pattern, nil
		case "+", "include":
			return "+ " + pattern, nil
		}
	}
	return "", fmt.Errorf("filter rule %q is not implemented; only exclude (-), include (+) and clear (!) are", line)
}

// FromFile reads the rules of --exclude-from and --include-from, one pattern
// in a line. Empty lines and lines that start with # or ; are comments.
func FromFile(path, prefix string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line != "!" && !strings.HasPrefix(line, "- ") && !strings.HasPrefix(line, "+ ") {
			line = prefix + line
		}
		lines = append(lines, line)
	}
	return lines, scanner.Err()
}

// Parse builds a List from rules as they are on the wire.
func Parse(lines []string) (*List, error) {
	l := &List{}
	for _, line := range lines {
		if err := l.add(line); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// exclude.c:add_rule
func (l *List) add(line string) error {
	if line == "!" {
		l.rules = nil
		return nil
	}
	pattern, include := strings.CutPrefix(line, "+ ")
	if !include {
		pattern = strings.TrimPrefix(line, "- ")
	}
	r := rule{include: include}
	below := false
	if trimmed, ok := strings.CutSuffix(pattern, "/***"); ok && trimmed != "" {
		pattern, below = trimmed, true
	}
	if trimmed, ok := strings.CutSuffix(pattern, "/"); ok && trimmed != "" {
		pattern, r.dirOnly = trimmed, true
	}
	if pattern == "" {
		return fmt.Errorf("filter rule %q has no pattern", line)
	}
	expr, err := translate(pattern)
	if err != nil {
		return fmt.Errorf("filter rule %q: %v", line, err)
	}
	if r.name, err = regexp.Compile(expr + "$"); err != nil {
		return fmt.Errorf("filter rule %q: %v", line, err)
	}
	if below {
		r.dirOnly = true
		if r.contents, err = regexp.Compile(expr + "/"); err != nil {
			return fmt.Errorf("filter rule %q: %v", line, err)
		}
	}
	l.rules = append(l.rules, r)
	return nil
}

// translate turns a pattern into an expression for a name with a / in front.
func translate(pattern string) (string, error) {
	pattern = byteRunes(pattern)
	var b strings.Builder
	b.WriteString("(?s)")
	wild := strings.ContainsAny(pattern, "*?[")
	switch {
	case strings.HasPrefix(pattern, "/"):
		b.WriteString("^")
	case strings.HasPrefix(pattern, "**"):
		b.WriteString("^")
	default:
		b.WriteString("/")
	}
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case !wild:
			b.WriteString(regexp.QuoteMeta(pattern[i:]))
			return b.String(), nil
		case c == '*' && strings.HasPrefix(pattern[i:], "**"):
			for i+1 < len(pattern) && pattern[i+1] == '*' {
				i++
			}
			b.WriteString(".*")
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '\\' && i+1 < len(pattern):
			i++
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		case c == '[':
			class, length := translateClass(pattern[i:])
			if length == 0 {
				return "", fmt.Errorf("[ without ]")
			}
			b.WriteString(class)
			i += length - 1
		case c < 0x80:
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), nil
}

// byteRunes makes one rune of every byte, because rsync compares bytes: ?
// does not match é, and a name need not be valid UTF-8.
func byteRunes(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return r >= 0x80 }) {
		return s
	}
	runes := make([]rune, len(s))
	for i := range len(s) {
		runes[i] = rune(s[i])
	}
	return string(runes)
}

// translateClass translates the [...] that pattern starts with and returns
// how long it was, or 0 when it does not end.
func translateClass(pattern string) (string, int) {
	var b strings.Builder
	b.WriteString("[")
	i := 1
	if i < len(pattern) && (pattern[i] == '!' || pattern[i] == '^') {
		// A class never matches a slash.
		b.WriteString("^/")
		i++
	}
	for first := true; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c == ']' && !first:
			b.WriteString("]")
			return b.String(), i + 1
		case c == '[' && strings.HasPrefix(pattern[i:], "[:"):
			end := strings.Index(pattern[i:], ":]")
			if end < 0 {
				return "", 0
			}
			b.WriteString(pattern[i : i+end+2])
			i += end + 1
		case c == '\\' && i+1 < len(pattern):
			i++
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		case c == ']' || c == '[' || c == '^' || c == '&' || c == '~':
			b.WriteString(`\` + string(c))
		default:
			b.WriteByte(c)
		}
		first = false
	}
	return "", 0
}

// Excluded reports whether the rules leave out name, a path relative to the
// top of the transfer. The caller must not look below an excluded directory.
//
// exclude.c:check_filter
func (l *List) Excluded(name string, dir bool) bool {
	if l == nil || name == "." || name == "" {
		return false
	}
	name = "/" + byteRunes(name)
	for _, r := range l.rules {
		if (dir || !r.dirOnly) && r.name.MatchString(name) ||
			r.contents != nil && r.contents.MatchString(name) {
			return !r.include
		}
	}
	return false
}

// Receive reads a list from the peer.
//
// exclude.c:recv_filter_list
func Receive(c *rsyncwire.Conn) (*List, error) {
	const bigpathbuflen = 4096 + 1024 // matches rsync.h
	l := &List{}
	for {
		length, err := c.ReadInt32()
		if err != nil {
			return nil, err
		}
		if length == 0 {
			return l, nil
		}
		if length < 0 || length >= bigpathbuflen {
			return nil, fmt.Errorf("overflow: filter rule length=%d", length)
		}
		line := make([]byte, length)
		if _, err := io.ReadFull(c.Reader, line); err != nil {
			return nil, err
		}
		if err := l.add(string(line)); err != nil {
			return nil, err
		}
	}
}

// Send writes lines and the end of the list to the peer.
//
// exclude.c:send_filter_list
func Send(c *rsyncwire.Conn, lines []string) error {
	for _, line := range lines {
		if err := c.WriteInt32(int32(len(line))); err != nil {
			return err
		}
		if err := c.WriteString(line); err != nil {
			return err
		}
	}
	return c.WriteInt32(0)
}
