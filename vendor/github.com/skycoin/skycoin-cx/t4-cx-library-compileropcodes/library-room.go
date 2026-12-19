package compileropcodes

// LibraryRoom bounds the library, fixed before the run so no call but the
// ones that run the Go compiler allocates (D152).
type LibraryRoom struct {
	LibraryRoomSourceFiles int
	LibraryRoomSourceBytes int
	LibraryRoomAsts        int
	LibraryRoomErrors      int
	LibraryRoomErrorBytes  int
}
