package textsections

// TextSectionEntry is one entry line of a section.
type TextSectionEntry struct {
	// TextSectionEntryLine is the line number in the file, from 1.
	TextSectionEntryLine int
	TextSectionEntryText TextSectionEntryLineText
}
