package gidtag

// Range is a block of tags kept for one part of CX.
type Range struct {
	RangeName  RangeDescriptionText
	RangeFirst uint8
	RangeLast  uint8
}
