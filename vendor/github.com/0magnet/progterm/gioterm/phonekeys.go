//go:build (cgo && unix) || js

package gioterm

import (
	"unicode"

	"github.com/0magnet/gio/io/key"

	"github.com/0magnet/progterm/glterm"
)

// phoneModifiers are the modifiers a phone gives the terminal without a
// keyboard that has them, as Termux does: Volume Down held is Ctrl, Volume Up
// held turns letters into special keys, and the extra keys row's CTRL and ALT
// apply to the next key. See https://wiki.termux.com/wiki/Touch_Keyboard.
type phoneModifiers struct {
	volumeDown, volumeUp bool // held
	ctrl, alt            bool // sticky, until the next key
	// extraKeysHidden is the extra keys row put away with Volume Up+Q or K.
	extraKeysHidden bool
}

// volume takes a volume button's press or release, and reports whether e was one.
func (m *phoneModifiers) volume(e key.Event) bool {
	switch e.Name {
	case key.NameVolumeDown:
		m.volumeDown = e.State == key.Press
	case key.NameVolumeUp:
		m.volumeUp = e.State == key.Press
	default:
		return false
	}
	return true
}

// release lets go of the held buttons, whose release a window that lost focus
// does not see.
func (m *phoneModifiers) release() {
	m.volumeDown, m.volumeUp = false, false
}

// key adds the held and sticky modifiers to a key press, and ends the sticky ones.
func (m *phoneModifiers) key(ke glterm.KeyEvent) glterm.KeyEvent {
	if m.volumeDown || m.ctrl {
		ke.Mods |= glterm.Ctrl
	}
	if m.alt {
		ke.Mods |= glterm.Alt
	}
	m.ctrl, m.alt = false, false
	return ke
}

// text is typed text as key presses with the modifiers, or nil when none is
// on and the text goes as it is. The sticky modifiers apply to the first rune.
func (m *phoneModifiers) text(s string) []glterm.KeyEvent {
	if !m.volumeDown && !m.volumeUp && !m.ctrl && !m.alt {
		return nil
	}
	keys := []glterm.KeyEvent{}
	for _, r := range s {
		if m.volumeUp {
			if ke, ok := m.volumeUpKey(r); ok {
				keys = append(keys, ke)
			}
			continue
		}
		keys = append(keys, m.key(glterm.KeyEvent{Rune: r}))
	}
	return keys
}

// volumeUpKey is what a rune typed with Volume Up held sends, from Termux's
// table, and false for one that sends nothing.
func (m *phoneModifiers) volumeUpKey(r rune) (glterm.KeyEvent, bool) {
	named := map[rune]glterm.Key{
		'w': glterm.KeyUp, 'a': glterm.KeyLeft, 's': glterm.KeyDown, 'd': glterm.KeyRight,
		'p': glterm.KeyPageUp, 'n': glterm.KeyPageDown, 't': glterm.KeyTab, 'i': glterm.KeyInsert,
		'e': glterm.KeyEscape,
		'1': glterm.KeyF1, '2': glterm.KeyF2, '3': glterm.KeyF3, '4': glterm.KeyF4, '5': glterm.KeyF5,
		'6': glterm.KeyF6, '7': glterm.KeyF7, '8': glterm.KeyF8, '9': glterm.KeyF9, '0': glterm.KeyF10,
	}
	r = unicode.ToLower(r)
	if k, ok := named[r]; ok {
		return glterm.KeyEvent{Key: k}, true
	}
	switch r {
	case 'h':
		return glterm.KeyEvent{Rune: '~'}, true
	case 'u':
		return glterm.KeyEvent{Rune: '_'}, true
	case 'l':
		return glterm.KeyEvent{Rune: '|'}, true
	case '.':
		return glterm.KeyEvent{Rune: '\\', Mods: glterm.Ctrl}, true // SIGQUIT
	case 'b', 'f', 'x':
		return glterm.KeyEvent{Rune: r, Mods: glterm.Alt}, true
	case 'q', 'k':
		m.extraKeysHidden = !m.extraKeysHidden
	}
	return glterm.KeyEvent{}, false
}
