// Package chatpage pkg/skychat/chatpage/scan.go c4-app-chat
package chatpage

import (
	"errors"
	"io"
	"net/http"
)

// scanMaxBytes caps the camera frame the page posts to chat/scan. The page
// sends a JPEG of at most 640 pixels a side, well under this.
const scanMaxBytes = 1 << 20

// scanMaxPixels caps the decoded frame, so a small JPEG that claims a huge
// size is refused before it is decoded.
const scanMaxPixels = 4 << 20

var (
	// errQRNotFound is a frame with no readable QR code in it.
	errQRNotFound = errors.New("no QR code in the frame")
	// errQRUnsupported is a build without the QR decoder.
	errQRUnsupported = errors.New("this build cannot read QR codes")
)

// Scan decodes the QR code in the camera frame posted as the body, for a
// browser without BarcodeDetector. No code in the frame answers 204.
func (s *Server) Scan(w http.ResponseWriter, r *http.Request) {
	frame, err := io.ReadAll(http.MaxBytesReader(w, r.Body, scanMaxBytes))
	if err != nil {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	text, err := QRDecode(frame)
	switch {
	case errors.Is(err, errQRNotFound):
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errQRUnsupported):
		http.Error(w, err.Error(), http.StatusNotImplemented)
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, text) //nolint:errcheck
	}
}
