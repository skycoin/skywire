package ast

// SerializeCodec compresses the serialized bytes, as t0-cx-compiler-compression does. The
// interface keeps the compressor out of the packages that only load programs.
type SerializeCodec interface {
	Compress(src []byte) ([]byte, error)
	Decompress(src []byte) ([]byte, error)
}
