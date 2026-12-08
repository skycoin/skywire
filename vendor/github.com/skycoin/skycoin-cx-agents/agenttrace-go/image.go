package agenttrace

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
)

// Image is an image a model request carried, by its hash and size. A
// trace never holds the bytes of an image.
type Image struct {
	Path      string `json:"path,omitempty"`
	SHA256    string `json:"sha256"`
	Bytes     int    `json:"bytes"`
	MediaType string `json:"media_type,omitempty"`
}

// imageBase64Pattern is an Anthropic base64 image source.
var imageBase64Pattern = regexp.MustCompile(`\{"type":"base64","media_type":"([^"\\]*)","data":"([A-Za-z0-9+/=]*)"\}`)

// ImagesRedact replaces the data of each base64 image source of request
// with the SHA-256 and size of the decoded bytes, and returns the images.
func ImagesRedact(request []byte) ([]byte, []Image) {
	var images []Image
	redacted := imageBase64Pattern.ReplaceAllFunc(request, func(source []byte) []byte {
		match := imageBase64Pattern.FindSubmatch(source)
		imageBytes, err := base64.StdEncoding.DecodeString(string(match[2]))
		if err != nil {
			imageBytes = match[2]
		}
		sum := sha256.Sum256(imageBytes)
		image := Image{SHA256: hex.EncodeToString(sum[:]), Bytes: len(imageBytes), MediaType: string(match[1])}
		images = append(images, image)
		return fmt.Appendf(nil, `{"type":"base64","media_type":%q,"sha256":%q,"bytes":%d}`, image.MediaType, image.SHA256, image.Bytes)
	})
	return redacted, images
}

// imagesJoin is the images of an exchange: those the host named, with the
// path, and those found in the request, which a host with the request as
// sent upstream sees. An image found that the host named is not added again.
func imagesJoin(named, found []Image) []Image {
	images := append([]Image(nil), named...)
	for _, image := range found {
		known := false
		for i := range images {
			if images[i].SHA256 == image.SHA256 {
				known = true
				if images[i].MediaType == "" {
					images[i].MediaType = image.MediaType
				}
			}
		}
		if !known {
			images = append(images, image)
		}
	}
	return images
}
