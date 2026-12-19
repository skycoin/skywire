package ir

// ImageFileProblem says why ImageFileDecode refused a file.
type ImageFileProblem uint32

const (
	// ImageFileProblemNone is a file that decoded.
	ImageFileProblemNone ImageFileProblem = iota
	// ImageFileProblemMagic is a file that does not start with imageFileMagicBytes.
	ImageFileProblemMagic
	// ImageFileProblemVersion is a file another cx version wrote.
	ImageFileProblemVersion
	// ImageFileProblemTruncated is a file that ends inside a field or has
	// bytes after the last one.
	ImageFileProblemTruncated
)
