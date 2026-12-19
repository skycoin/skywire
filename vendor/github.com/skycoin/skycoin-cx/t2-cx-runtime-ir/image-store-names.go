package ir

// imageStoreNames are the names of the file, function and variable name
// tables of an image, by name Gid, 0 for an empty name. The store reads
// and writes them in place of the strings of Image, so the run path has no
// string (STRHOT, D139).
type imageStoreNames struct {
	namesFile     []int64
	namesFunction []int64
	namesLocal    []int64
}
