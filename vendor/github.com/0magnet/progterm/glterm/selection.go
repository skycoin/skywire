package glterm

import (
	"strings"

	"github.com/0magnet/xterm-go/vt"
)

// Pos is a cell in the buffer. Line counts from the first line the buffer
// ever held, so it stays on its text as the view scrolls and as a full
// scrollback drops its oldest lines.
type Pos struct{ Line, Col int }

func (p Pos) before(q Pos) bool { return p.Line < q.Line || (p.Line == q.Line && p.Col < q.Col) }

// ViewportLine is the Pos.Line of the first row t shows.
func ViewportLine(t *vt.Terminal) int { return t.Buffer().LinesTrimmed + t.Buffer().YDisp }

// Unit is what a selection grows by as it is dragged.
type Unit int

// A single click selects by character, a double click by word and a triple
// click by line.
const (
	ByChar Unit = iota
	ByWord
	ByLine
)

// Selection is the text the mouse has marked. The zero value selects nothing.
type Selection struct {
	anchor, head Pos
	unit         Unit
	// The buffer it was made in and its width then: another buffer, or lines
	// wrapped to another width, leave its positions without a meaning.
	buffer *vt.Buffer
	cols   int
}

// Start begins a selection at p in t's buffer, by unit.
func (s *Selection) Start(t *vt.Terminal, p Pos, unit Unit) {
	*s = Selection{anchor: p, head: p, unit: unit, buffer: t.Buffer(), cols: t.Cols()}
}

// Extend moves the selection's free end to p.
func (s *Selection) Extend(p Pos) { s.head = p }

// Clear selects nothing.
func (s *Selection) Clear() { *s = Selection{} }

// All selects every line of t's buffer.
func (s *Selection) All(t *vt.Terminal) {
	first := t.Buffer().LinesTrimmed
	s.Start(t, Pos{first, 0}, ByChar)
	s.Extend(Pos{first + t.Buffer().Lines.Length() - 1, t.Cols() - 1})
}

// Empty reports whether nothing in t is selected: no selection, a single
// click that has not moved, or text t no longer holds.
func (s *Selection) Empty(t *vt.Terminal) bool {
	if s.buffer == nil || s.buffer != t.Buffer() || s.cols != t.Cols() {
		return true
	}
	if s.unit == ByChar && s.anchor == s.head {
		return true
	}
	return max(s.anchor.Line, s.head.Line) < s.buffer.LinesTrimmed
}

// span is the selection's first and last cells, inclusive, widened to its
// unit against t's buffer and without the lines the buffer has dropped.
func (s *Selection) span(t *vt.Terminal) (from, to Pos) {
	from, to = s.anchor, s.head
	if to.before(from) {
		from, to = to, from
	}
	switch s.unit {
	case ByWord:
		from.Col, _ = wordAt(t, from)
		_, to.Col = wordAt(t, to)
	case ByLine:
		from.Col, to.Col = 0, t.Cols()-1
	}
	if first := t.Buffer().LinesTrimmed; from.Line < first {
		from = Pos{first, 0}
	}
	return from, to
}

// Contains reports whether the cell at column col of line, a Pos.Line, is selected.
func (s *Selection) Contains(t *vt.Terminal, line, col int) bool {
	if s.Empty(t) {
		return false
	}
	from, to := s.span(t)
	p := Pos{line, col}
	return !p.before(from) && !to.before(p)
}

// Text is the selected text: rows joined by newlines, except where a row
// wrapped onto the next, and trailing blanks dropped.
func (s *Selection) Text(t *vt.Terminal) string {
	if s.Empty(t) {
		return ""
	}
	from, to := s.span(t)
	buf := t.Buffer()
	var b strings.Builder
	first := buf.LinesTrimmed
	for i := from.Line; i <= to.Line && i-first < buf.Lines.Length(); i++ {
		line := buf.Lines.Get(i - first)
		if line == nil {
			continue
		}
		start, end := 0, t.Cols()
		if i == from.Line {
			start = from.Col
		}
		if i == to.Line {
			end = to.Col + 1
		}
		if i > from.Line && !line.IsWrapped {
			b.WriteByte('\n')
		}
		b.WriteString(line.TranslateToString(true, start, end))
	}
	return b.String()
}

// wordAt is the first and last column of the word at p: a run of anything
// but blanks and the punctuation that usually separates words in a terminal.
func wordAt(t *vt.Terminal, p Pos) (first, last int) {
	buf := t.Buffer()
	i := p.Line - buf.LinesTrimmed
	if i < 0 || i >= buf.Lines.Length() {
		return p.Col, p.Col
	}
	line := buf.Lines.Get(i)
	if line == nil {
		return p.Col, p.Col
	}
	at := func(c int) string { return line.GetString(c) }
	in := func(c int) bool {
		ch := at(c)
		return ch != "" && ch != " " && !strings.ContainsAny(ch, "\t\"'`()[]{}<>|;,")
	}
	first, last = p.Col, p.Col
	if !in(p.Col) {
		return first, last
	}
	for first > 0 && in(first-1) {
		first--
	}
	for last < line.Length-1 && in(last+1) {
		last++
	}
	return first, last
}

// Span is the selection's first and last cells, inclusive and widened to its
// unit against t's buffer, and false when nothing is selected.
func (s *Selection) Span(t *vt.Terminal) (from, to Pos, ok bool) {
	if s.Empty(t) {
		return from, to, false
	}
	from, to = s.span(t)
	return from, to, true
}
