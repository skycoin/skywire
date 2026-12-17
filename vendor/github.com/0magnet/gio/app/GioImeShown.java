// SPDX-License-Identifier: Unlicense OR MIT

package org.gioui;

// GioImeShown is the editor state an input method reads, in runes. It is
// never changed once made; an edit returns a new one.
final class GioImeShown {
	static final GioImeShown EMPTY = new GioImeShown("", 0, 0, 0, -1, -1);

	// text is the snippet, which starts offset runes into the editor content.
	final String text;
	final int offset;
	final int selStart, selEnd;
	// compStart and compEnd are -1 when nothing is being composed.
	final int compStart, compEnd;

	GioImeShown(String text, int offset, int selStart, int selEnd, int compStart, int compEnd) {
		this.text = text;
		this.offset = offset;
		this.selStart = selStart;
		this.selEnd = selEnd;
		this.compStart = compStart;
		this.compEnd = compEnd;
	}

	// toUTF16 converts a rune index into Java characters, as
	// editorState.UTF16Index does.
	int toUTF16(int runes) {
		if (runes == -1) {
			return -1;
		}
		if (runes < offset) {
			return runes;
		}
		int n = Math.min(runes - offset, text.codePointCount(0, text.length()));
		return offset + text.offsetByCodePoints(0, n) + (runes - offset - n);
	}

	// toRunes converts a Java character index into runes, as
	// editorState.RunesIndex does.
	int toRunes(int chars) {
		if (chars == -1) {
			return -1;
		}
		if (chars < offset) {
			return chars;
		}
		int n = Math.min(chars - offset, text.length());
		return offset + text.codePointCount(0, n) + (chars - offset - n);
	}

	// substringRunes returns the text from start to end in runes, cut to the snippet.
	String substringRunes(int start, int end) {
		int runes = text.codePointCount(0, text.length());
		start = Math.max(0, Math.min(start - offset, runes));
		end = Math.max(0, Math.min(end - offset, runes));
		if (end < start) {
			end = start;
		}
		return text.substring(text.offsetByCodePoints(0, start), text.offsetByCodePoints(0, end));
	}

	// replaced is the state after the runes from start to end become str, as
	// editorState.Replace makes it.
	GioImeShown replaced(int start, int end, String str) {
		if (start > end) {
			int t = start;
			start = end;
			end = t;
		}
		int[] old = text.codePoints().toArray();
		int[] repl = str.codePoints().toArray();
		int newEnd = start + repl.length;
		int sStart = offset, sEnd = offset + old.length;
		if (end < sStart || start > sEnd) {
			old = new int[0];
			sStart = start;
			sEnd = start;
		}
		StringBuilder b = new StringBuilder();
		if (start - sStart > 0) {
			b.append(new String(old, 0, start - sStart));
		}
		b.append(str);
		if (end < sEnd) {
			b.append(new String(old, end - sStart, sEnd - end));
		}
		int cs = compStart, ce = compEnd;
		if (cs != -1) {
			cs = adjust(cs, start, end, newEnd);
			ce = adjust(ce, start, end, newEnd);
		}
		return new GioImeShown(b.toString(), Math.min(sStart, start),
			adjust(selStart, start, end, newEnd), adjust(selEnd, start, end, newEnd), cs, ce);
	}

	private static int adjust(int pos, int start, int end, int newEnd) {
		if (newEnd < pos && pos <= end) {
			return newEnd;
		}
		if (end < pos) {
			return pos + newEnd - end;
		}
		return pos;
	}

	GioImeShown withSelection(int start, int end) {
		return new GioImeShown(text, offset, start, end, compStart, compEnd);
	}

	GioImeShown withComposing(int start, int end) {
		return new GioImeShown(text, offset, selStart, selEnd, start, end);
	}

	// composed replaces the composing region, or else the selection, with str
	// and puts the cursor relCursor from it, as GioView.composingTextSet does.
	// A commit leaves nothing composing.
	GioImeShown composed(String str, int relCursor, boolean commit) {
		int start = compStart, end = compEnd;
		if (start == -1 || end == -1) {
			start = selStart;
			end = selEnd;
		}
		GioImeShown s = replaced(start, end, str);
		int runes = str.codePointCount(0, str.length());
		int cursor = start;
		if (relCursor > 0) {
			cursor += runes;
			relCursor--;
		}
		cursor = s.toRunes(s.toUTF16(cursor) + relCursor);
		if (commit) {
			return new GioImeShown(s.text, s.offset, cursor, cursor, -1, -1);
		}
		return new GioImeShown(s.text, s.offset, cursor, cursor, start, start + runes);
	}

	// inserted types str over the selection, as callbacks.EditorInsert does.
	GioImeShown inserted(String str) {
		int start = Math.min(selStart, selEnd);
		GioImeShown s = replaced(selStart, selEnd, str);
		int cursor = start + str.codePointCount(0, str.length());
		return s.withSelection(cursor, cursor);
	}

	// deleted deletes before and after runes around the selection, as
	// GioView.surroundingDelete does.
	GioImeShown deleted(int before, int after) {
		GioImeShown s = this;
		if (after > 0) {
			s = s.replaced(s.selEnd, s.selEnd + after, "");
		}
		if (before > 0) {
			s = s.replaced(s.selStart - before, s.selStart, "");
		}
		return s;
	}
}
