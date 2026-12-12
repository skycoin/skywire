package gioterm

import (
	"strings"

	"github.com/0magnet/gio/io/input"
	"github.com/0magnet/gio/io/key"
)

// imeMax is how long the mirrored text grows before it is let go, which
// restarts the input method once.
const imeMax = 4096

// imeMirror is the text an input method believes it is editing. A terminal
// has no text field, but Gio restarts the input method whenever the app's
// snippet differs from its own, and a key typed during a restart is lost.
// So the typed text is kept here and reported back, and an edit to text
// already sent becomes backspaces and retyping.
type imeMirror struct {
	text []rune
	// base is where the line being typed starts. A key such as Enter moves
	// it to the end, leaving the text as it is, so the input method is not
	// restarted; an edit never erases before it.
	base int
	// erased runes before erasedEnd were erased by Backspace keys but are
	// still reported. A restart would end a held Backspace's repeat.
	erased, erasedEnd int
}

// edit applies e, and returns how many runes to erase from the end of what
// the terminal was sent and what to type after.
func (m *imeMirror) edit(e key.EditEvent) (erase int, typed string) {
	start, end := min(e.Range.Start, e.Range.End), max(e.Range.Start, e.Range.End)
	if m.erased > 0 {
		// The range counts the erased runes. A delete keeps its length, as
		// it means to erase more of what the terminal shows.
		length := end - start
		start, end = m.unerased(start), m.unerased(end)
		if e.Text == "" && length > 0 {
			start = max(0, end-length)
		}
		m.settle()
	}
	n := len(m.text)
	start, end = max(0, min(start, n)), max(0, min(end, n))
	text := []rune(e.Text)
	// An input method composing a word retypes it whole, including what was
	// already sent before base. That part is kept as it is, and only the rest goes.
	if sent := m.text[start:max(start, min(m.base, end))]; start < m.base && end >= m.base && strings.HasPrefix(e.Text, string(sent)) {
		m.text = append(append([]rune(string(m.text[:start])), text...), m.text[end:]...)
		return n - m.base, string(text[len(sent):]) + string(m.text[start+len(text):])
	}
	start, end = max(m.base, start), max(m.base, end)
	tail := string(m.text[end:])
	m.text = append(append([]rune(string(m.text[:start])), text...), m.text[end:]...)
	return n - start, e.Text + tail
}

// newLine starts a line after a key that ends it or moves the terminal's
// cursor, and lets the text go once it is long.
func (m *imeMirror) newLine() {
	m.settle()
	if len(m.text) > imeMax {
		m.text = m.text[:0]
	}
	m.base = len(m.text)
}

// backspace notes that a Backspace key erased the line's last rune. The text
// keeps it until the next edit or line, so the input method is not restarted
// while the key is held.
func (m *imeMirror) backspace() {
	if m.erased == 0 {
		m.erasedEnd = len(m.text)
	}
	if m.erasedEnd-m.erased > m.base {
		m.erased++
	}
}

// settle drops the runes Backspace keys erased.
func (m *imeMirror) settle() {
	if m.erased > 0 {
		m.text = append(m.text[:m.erasedEnd-m.erased], m.text[m.erasedEnd:]...)
		m.erased = 0
	}
}

// unerased maps a position in the reported text to the same place in the
// text without the erased runes.
func (m *imeMirror) unerased(p int) int {
	switch from := m.erasedEnd - m.erased; {
	case p >= m.erasedEnd:
		return p - m.erased
	case p > from:
		return from
	}
	return p
}

// report tells the input method the text and the caret at its end.
func (m *imeMirror) report(exec func(input.Command), tag *int) {
	n := len(m.text)
	exec(key.SnippetCmd{Tag: tag, Snippet: key.Snippet{Range: key.Range{End: n}, Text: string(m.text)}})
	exec(key.SelectionCmd{Tag: tag, Range: key.Range{Start: n, End: n}})
}
