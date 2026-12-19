package gidtag

// Tag is one row of Table. TagName is also the name of its generated
// constant and its entry in NameTable. TagOwner is the package that makes
// Gids of the tag.
type Tag struct {
	TagName    TagConstantName
	TagValue   uint8
	TagVariant Variant
	TagRange   Range
	TagOwner   TagOwnerDirectoryName
}
