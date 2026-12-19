package textsections

import (
	"strings"
)

// TextSection is one section of a file.
type TextSection struct {
	TextSectionName    TextSectionHeaderName
	TextSectionColumns []TextSectionColumnName
	TextSectionEntries []TextSectionEntry
}

// TextSectionColumnsParse returns the column names of the text after the
// brackets of a header line, split at spaces.
func TextSectionColumnsParse(columnsText string) []TextSectionColumnName {
	var columns []TextSectionColumnName
	for _, column := range strings.Fields(columnsText) {
		columns = append(columns, TextSectionColumnName(column))
	}
	return columns
}

// TextSectionFind returns the first section named sectionName.
func TextSectionFind(sections []TextSection, sectionName TextSectionHeaderName) (TextSection, bool) {
	for _, section := range sections {
		if section.TextSectionName == sectionName {
			return section, true
		}
	}
	return TextSection{}, false
}
