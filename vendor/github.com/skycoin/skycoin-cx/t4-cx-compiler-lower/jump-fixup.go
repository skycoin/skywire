package lower

// jumpFixup is a jump target still in expression indexes.
type jumpFixup struct {
	jumpFixupPc          uint32
	jumpFixupTrue        int
	jumpFixupFalse       int
	jumpFixupConditional bool
}
