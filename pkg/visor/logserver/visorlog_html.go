// Package logserver pkg/visor/logserver/visorlog_html.go c3-vis-core
// Colored HTML view of /skywire.log, self-contained and HTML-escaped so a log line cannot
// inject markup. ?raw=1 returns the file verbatim for scrapers.
package logserver

import (
	"bufio"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// htmlLogPreamble is the head and opening body of the log view, with a script that follows
// the newest line until the reader scrolls up.
const htmlLogPreamble = `<!doctype html><html><head><meta charset="utf-8"><title>skywire.log</title>` +
	`<style>` +
	`body{background:#0a0a0a;color:#d0d0d0;font-family:'DejaVu Sans Mono',Menlo,Consolas,monospace;` +
	`font-size:13px;line-height:1.35;margin:0;padding:12px}` +
	`pre{margin:0;white-space:pre-wrap;word-break:break-word}` +
	`</style></head><body>` +
	`<script>(function(){var stick=true;` +
	`addEventListener('scroll',function(){stick=(window.innerHeight+window.scrollY)>=document.documentElement.scrollHeight-40;});` +
	`setInterval(function(){if(stick)window.scrollTo(0,document.documentElement.scrollHeight);},500);})();</script>` +
	`<pre>`

// logRotatedNotice is emitted inline when the underlying file is rotated or
// truncated out from under the tail, so the reader sees the discontinuity.
const logRotatedNotice = `<span style="color:#808080">--- log rotated ---</span>` + "\n"

// logFollowPollInterval is how often the streaming view checks for new lines at EOF. It
// matches the follow mode in visorlog_filter.go.
const logFollowPollInterval = 250 * time.Millisecond

// levelColors maps an upper-case logrus level to a CSS color, tuned brighter than logrus's
// for a near-black background.
var levelColors = map[string]string{
	"TRACE":   "#808080",
	"DEBUG":   "#5f87ff",
	"INFO":    "#5fd75f",
	"WARN":    "#d7d75f",
	"WARNING": "#d7d75f",
	"ERROR":   "#ff5f5f",
	"FATAL":   "#ff0000",
	"PANIC":   "#ff0000",
}

// boldLevels render with extra weight — these are the ones you don't want to
// scroll past.
var boldLevels = map[string]bool{
	"FATAL": true,
	"PANIC": true,
}

// Element colors like logrus's console formatter, with the message brightest.
const (
	colorTimestamp = "#808080" // dim gray — `[<iso8601>]`
	colorMessage   = "#e0e0e0" // bright/light — the human-readable message
	colorFieldKey  = "#8a8a8a" // dimmer — `key=` of a structured field
	colorDefault   = "#d0d0d0" // fallback level color
)

// logLineRE splits "[time] LEVEL [module]: rest" into groups 1 to 4. The rest is optional.
var logLineRE = regexp.MustCompile(
	`^(\[[^\]]+\])\s+(TRACE|DEBUG|INFO|WARN|WARNING|ERROR|FATAL|PANIC)\s+(\[[^\]]+\]):?\s?(.*)$`)

// fieldRE matches a trailing run of `key=value` structured fields. logrus
// emits these space-separated after the message; values may be quoted.
var fieldRE = regexp.MustCompile(`([A-Za-z0-9_.\-]+)=("[^"]*"|\S*)`)

// renderVisorLogHTML streams logFile as a chunked HTML page, then tails it until the client
// leaves, reopening it on rotation or truncation.
func renderVisorLogHTML(w http.ResponseWriter, req *http.Request, logFile string) {
	f, err := os.Open(logFile) //nolint:gosec // path comes from localPath config, not request
	if err != nil {
		writeString(w, http.StatusInternalServerError, "open skywire.log: %v", err)
		return
	}
	defer func() { _ = f.Close() }() //nolint:errcheck // f is reassigned on rotation; close the final fd

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	// Page head + terminal styling. <pre> preserves the log's own spacing;
	// per-line <span>s carry the level color.
	if _, werr := io.WriteString(w, htmlLogPreamble); werr != nil {
		return
	}
	flush(w)

	r := bufio.NewReaderSize(f, 64*1024)
	ctx := req.Context()
	var offset int64 // bytes consumed — used to detect rotation/truncation
	caughtUp := false
	batch := 0
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		line, rerr := r.ReadString('\n')
		if len(line) > 0 {
			offset += int64(len(line))
			if _, werr := io.WriteString(w, colorizeLine(line)); werr != nil {
				return // client gone
			}
			if caughtUp {
				// Live phase: flush every line for minimal latency.
				flush(w)
			} else {
				// Backlog phase: flush in batches to avoid a chunk per line.
				batch++
				if batch%256 == 0 {
					flush(w)
				}
			}
			continue
		}
		if rerr != nil && rerr != io.EOF {
			return
		}
		// EOF — caught up to the end of the file.
		if !caughtUp {
			caughtUp = true
			flush(w) // push the remaining backlog now
		}
		// Rotation/truncation: the path now resolves to a file smaller than
		// where we are reading — reopen from the start of the new file.
		if fi, serr := os.Stat(logFile); serr == nil && fi.Size() < offset {
			if nf, oerr := os.Open(logFile); oerr == nil { //nolint:gosec // path from config, not request
				_ = f.Close() //nolint:errcheck
				f = nf
				r.Reset(f)
				offset = 0
				_, _ = io.WriteString(w, logRotatedNotice) //nolint:errcheck
				flush(w)
				continue
			}
		}
		// Poll for appends.
		select {
		case <-ctx.Done():
			return
		case <-time.After(logFollowPollInterval):
		}
	}
}

// colorizeLine renders one raw log line as colored, escaped HTML. Lines of other shapes are
// escaped in the default color.
func colorizeLine(line string) string {
	// Preserve the trailing newline outside the spans so copy-paste keeps
	// line breaks; strip it for parsing.
	nl := ""
	body := line
	if strings.HasSuffix(body, "\n") {
		nl = "\n"
		body = strings.TrimSuffix(body, "\n")
	}
	if body == "" {
		return nl
	}

	m := logLineRE.FindStringSubmatch(body)
	if m == nil {
		// Non-standard line: escape and emit in the default text color.
		return html.EscapeString(body) + nl
	}
	ts, level, module, rest := m[1], m[2], m[3], m[4]

	levelColor, ok := levelColors[level]
	if !ok {
		levelColor = colorDefault
	}
	bold := ""
	if boldLevels[level] {
		bold = ";font-weight:bold"
	}

	var b strings.Builder
	// Timestamp — dim gray.
	b.WriteString(span(colorTimestamp, "", ts))
	b.WriteByte(' ')
	// LEVEL — level color (bold for FATAL/PANIC).
	b.WriteString(span(levelColor, bold, level))
	b.WriteByte(' ')
	// [module] — level color, keeps the bracketed tag visually tied to
	// the severity it belongs to.
	b.WriteString(span(levelColor, "", module))
	b.WriteString(": ")
	// Remainder: bright message, with any trailing key=value fields faded.
	b.WriteString(colorizeRest(rest))

	return b.String() + nl
}

// colorizeRest renders the message and key=value fields of a line, all HTML-escaped.
func colorizeRest(rest string) string {
	if rest == "" {
		return ""
	}
	// logrus appends fields after the message, so everything from the first field on is fields.
	loc := fieldRE.FindStringIndex(rest)
	if loc == nil {
		// No fields — the whole remainder is the message.
		return span(colorMessage, "", rest)
	}
	msg := rest[:loc[0]]
	fields := rest[loc[0]:]

	var b strings.Builder
	if msg != "" {
		b.WriteString(span(colorMessage, "", msg))
	}
	// Walk each key=value, coloring keys dim and values default. Any
	// separators (spaces) between matches are emitted escaped, default color.
	last := 0
	for _, idx := range fieldRE.FindAllStringSubmatchIndex(fields, -1) {
		if idx[0] > last {
			b.WriteString(html.EscapeString(fields[last:idx[0]]))
		}
		key := fields[idx[2]:idx[3]]
		val := fields[idx[4]:idx[5]]
		b.WriteString(span(colorFieldKey, "", key+"="))
		b.WriteString(span(colorDefault, "", val))
		last = idx[1]
	}
	if last < len(fields) {
		b.WriteString(html.EscapeString(fields[last:]))
	}
	return b.String()
}

// span wraps HTML-escaped text in a colored inline span. extra is appended to
// the style attribute (e.g. ";font-weight:bold") and may be empty.
func span(color, extra, text string) string {
	return fmt.Sprintf(`<span style="color:%s%s">%s</span>`, color, extra, html.EscapeString(text))
}
