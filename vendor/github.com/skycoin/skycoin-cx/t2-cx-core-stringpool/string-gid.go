package stringpool

// StringGid names one interned string. It has the Gid layout of
// docs/ObjectModel.md. Every slot keeps GidGenerationFirst, since an interned
// string is never released. StringGidNil is the empty string.
type StringGid int64
