//go:build !tinygo && !mobile

// Package chatpage pkg/skychat/chatpage/scan_qr.go c4-app-chat
package chatpage

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // camera frames
	_ "image/png"  // saved screenshots

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

// QRDecode reads the text of the QR code in a JPEG or PNG image.
func QRDecode(frame []byte) (string, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(frame))
	if err != nil {
		return "", err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > scanMaxPixels {
		return "", fmt.Errorf("frame of %dx%d pixels is too large", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(frame))
	if err != nil {
		return "", err
	}
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return "", err
	}
	hints := map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true}
	res, err := qrcode.NewQRCodeReader().Decode(bmp, hints)
	if err != nil {
		// Not found, checksum and format failures are all ReaderExceptions.
		var unread gozxing.ReaderException
		if errors.As(err, &unread) {
			return "", errQRNotFound
		}
		return "", err
	}
	return res.GetText(), nil
}
