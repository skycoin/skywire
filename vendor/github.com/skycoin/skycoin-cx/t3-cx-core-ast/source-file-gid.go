package ast

// SourceFileGid names one source file path in SourceFileMng, see #413. It has
// the Gid layout of docs/ObjectModel.md, and every slot keeps
// GidGenerationFirst, since a file is never released. SourceFileGidNil is no
// file, the empty path.
type SourceFileGid int64
