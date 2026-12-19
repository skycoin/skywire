package ir

// ImageStoreRoom bounds an ImageStore, fixed before the run so no call
// allocates (decision D153). Every count but the names is per image.
type ImageStoreRoom struct {
	ImageStoreRoomImages       int
	ImageStoreRoomFunctions    int
	ImageStoreRoomInstructions int
	ImageStoreRoomSlots        int
	ImageStoreRoomLines        int
	ImageStoreRoomLocals       int
	ImageStoreRoomSpans        int
	ImageStoreRoomFileNames    int
	ImageStoreRoomLocalNames   int
	ImageStoreRoomSegmentBytes int
	ImageStoreRoomTextBytes    int
	ImageStoreRoomNames        int
	ImageStoreRoomNameBytes    int
}
