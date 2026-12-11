package printer

// printerCompileErrorFormat is the text of one compile error code. In
// Format, %H is the "error: file:line:column" header, without a column of 0,
// %s the next operand as a StringGid and %d the next as an integer. %P is
// the next three operands as file:line:column, without a column of 0. %+ is
// "s" when the last integer is above 1, and %~ is " was" when it is 1 and
// "s were" otherwise.
// Stdout sends the text to stdout instead of stderr. Warning makes %H
// "warning: " for a record that does not fail the build.
type printerCompileErrorFormat struct {
	Format  printerCompileErrorTemplateText
	Stdout  bool
	Warning bool
}
