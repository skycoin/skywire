//go:build !tinygo && !mobile

package chatpage

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"github.com/stretchr/testify/require"
)

const scanTestText = "skychat://join/0279fc5a0a86e1e47c8d4b5ba5ed3f2c09e2c13e9fb9e3e1ad1e1fa3aaa1b8b0a4"

// scanTestFrame is a camera-like frame: a QR code of text on a grey
// background, encoded as JPEG or PNG.
func scanTestFrame(t *testing.T, text, format string) []byte {
	t.Helper()
	bm, err := qrcode.NewQRCodeWriter().Encode(text, gozxing.BarcodeFormat_QR_CODE, 300, 300, nil)
	require.NoError(t, err)
	frame := image.NewRGBA(image.Rect(0, 0, 640, 480))
	draw.Draw(frame, frame.Bounds(), &image.Uniform{color.Gray{Y: 200}}, image.Point{}, draw.Src)
	draw.Draw(frame, image.Rect(170, 90, 470, 390), bm, image.Point{}, draw.Src)
	var b bytes.Buffer
	if format == "png" {
		require.NoError(t, png.Encode(&b, frame))
	} else {
		require.NoError(t, jpeg.Encode(&b, frame, &jpeg.Options{Quality: 80}))
	}
	return b.Bytes()
}

func scanPost(body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/visors/local/chat/scan", bytes.NewReader(body))
	r.Header.Set("Content-Type", "image/jpeg")
	w := httptest.NewRecorder()
	(&Server{}).Serve(w, r, "scan", Target{PK: "local"})
	return w
}

func TestScanDecodesFrame(t *testing.T) {
	for _, format := range []string{"jpeg", "png"} {
		w := scanPost(scanTestFrame(t, scanTestText, format))
		require.Equal(t, http.StatusOK, w.Code, format)
		require.Equal(t, scanTestText, w.Body.String(), format)
	}
}

func TestScanFrameWithoutCode(t *testing.T) {
	frame := image.NewGray(image.Rect(0, 0, 320, 240))
	var b bytes.Buffer
	require.NoError(t, jpeg.Encode(&b, frame, nil))
	require.Equal(t, http.StatusNoContent, scanPost(b.Bytes()).Code)
}

func TestScanRefusesBadFrames(t *testing.T) {
	require.Equal(t, http.StatusBadRequest, scanPost([]byte("not an image")).Code)
	require.Equal(t, http.StatusRequestEntityTooLarge, scanPost(make([]byte, scanMaxBytes+1)).Code)

	huge := image.NewGray(image.Rect(0, 0, 4096, 2048))
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, huge))
	require.Less(t, b.Len(), scanMaxBytes)
	require.Equal(t, http.StatusBadRequest, scanPost(b.Bytes()).Code)
}

func TestScanRoute(t *testing.T) {
	var found bool
	for _, rt := range Routes {
		if rt.Path == "chat/scan" {
			found = rt.Method == http.MethodPost && rt.Op == "scan"
		}
	}
	require.True(t, found, "chat/scan is a POST route of the page")
}
