package modelbackend

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	agenttrace "github.com/skycoin/skycoin-cx-agents/agenttrace-go"
)

// An agent attaches an image to a message with a reference block in its
// request, never the bytes:
//
//	{"type":"image","source":{"type":"spiffs","path":"/spiffs/images/a.png"}}
//
// The client that posts the request (backendstore post, or the agent
// server for a run it started) reads the file below the run folder, checks
// it and replaces the source with the Anthropic base64 source. The tape
// keeps the request as the agent wrote it, and a net-image record per image
// with its SHA-256, which a replay checks against the file.

// ImageBytesMost is the largest image a request may carry, the 5 MB limit
// of the Anthropic API for one image.
const ImageBytesMost = 5 << 20

// ImageMediaTypes are the image types the Anthropic API takes.
var ImageMediaTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// Image is an image a request carried: its spiffs path, the hex SHA-256 and
// size of its bytes, and its media type.
type Image struct {
	Path      string
	SHA256    string
	Bytes     int
	MediaType string
}

// imageReferencePattern is the reference block as the agents write it.
var imageReferencePattern = regexp.MustCompile(`\{"type":"image","source":\{"type":"spiffs","path":("(?:[^"\\]|\\.)*")\}\}`)

// ImageReferenceHas says whether body holds an image reference, so a
// request without one is passed on untouched.
func ImageReferenceHas(body []byte) bool {
	return bytes.Contains(body, []byte(`"type":"spiffs"`))
}

// ImageReferencesResolve replaces each image reference of body with an
// Anthropic image block holding the file's bytes in base64. root is the
// run folder, which holds spiffs/. Everything else in body keeps its bytes.
func ImageReferencesResolve(body []byte, root string) ([]byte, []Image, error) {
	var images []Image
	var resolveErr error
	resolved := imageReferencePattern.ReplaceAllFunc(body, func(reference []byte) []byte {
		if resolveErr != nil {
			return reference
		}
		quoted := imageReferencePattern.FindSubmatch(reference)[1]
		var path string
		if err := json.Unmarshal(quoted, &path); err != nil {
			resolveErr = fmt.Errorf("image reference %s: %w", quoted, err)
			return reference
		}
		imageBytes, image, err := ImageRead(root, path)
		if err != nil {
			resolveErr = err
			return reference
		}
		images = append(images, image)
		return fmt.Appendf(nil, `{"type":"image","source":{"type":"base64","media_type":%q,"data":%q}}`, image.MediaType, base64.StdEncoding.EncodeToString(imageBytes))
	})
	if resolveErr != nil {
		return nil, nil, resolveErr
	}
	if ImageReferenceHas(resolved) {
		return nil, nil, errors.New(`the request holds a "spiffs" source that is not an image reference block`)
	}
	return resolved, images, nil
}

// imageFileRead reads rest below spiffs through an os.Root, so neither ..
// nor a symlink leaves the folder, and reads at most ImageBytesMost+1 bytes.
func imageFileRead(spiffs, rest string) ([]byte, error) {
	folder, err := os.OpenRoot(spiffs)
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	file, err := folder.Open(rest)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	imageBytes, err := io.ReadAll(io.LimitReader(file, ImageBytesMost+1))
	if err != nil {
		return nil, err
	}
	return imageBytes, nil
}

// ImageRead reads the image at the spiffs path below root and checks its
// path, size and type.
func ImageRead(root, path string) ([]byte, Image, error) {
	image := Image{Path: path}
	rest, found := strings.CutPrefix(path, "/spiffs/")
	if !found || rest == "" || strings.ContainsAny(path, "\\\t\n\r") || filepath.Clean("/"+rest) != "/"+rest {
		return nil, image, fmt.Errorf("image %s: the path must be a file below /spiffs/ without . or .. parts", path)
	}
	imageBytes, err := imageFileRead(filepath.Join(root, "spiffs"), rest)
	if err != nil {
		if pathError := (*os.PathError)(nil); errors.As(err, &pathError) {
			err = pathError.Err
		}
		return nil, image, fmt.Errorf("image %s: %w", path, err)
	}
	if len(imageBytes) > ImageBytesMost {
		return nil, image, fmt.Errorf("image %s: more than the %d bytes an image may have", path, ImageBytesMost)
	}
	image.MediaType = http.DetectContentType(imageBytes)
	known := false
	for _, mediaType := range ImageMediaTypes {
		known = known || image.MediaType == mediaType
	}
	if !known {
		return nil, image, fmt.Errorf("image %s: %s is not one of %s", path, image.MediaType, strings.Join(ImageMediaTypes, ", "))
	}
	sum := sha256.Sum256(imageBytes)
	image.SHA256, image.Bytes = hex.EncodeToString(sum[:]), len(imageBytes)
	return imageBytes, image, nil
}

// ImageErrorReply is the Anthropic error reply a client gives the agent in
// place of a request whose image it could not attach. Nothing is sent.
func ImageErrorReply(err error) []byte {
	reply, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "invalid_request_error", "message": err.Error()}})
	return reply
}

// ProviderReplyStatusLine is the first line a client prints for a reply: the
// status, and for each image of the request a tab separated "net-image"
// group of path, SHA-256, size and media type, which the agent records on
// its tape. A last field "retry-after=SECONDS" is how long the server asks to
// wait. A request without images and a server without it give the bare status.
func ProviderReplyStatusLine(status int, images []Image, retryAfterSecondsText string) string {
	fields := []string{strconv.Itoa(status)}
	for _, image := range images {
		fields = append(fields, "net-image", image.Path, image.SHA256, strconv.Itoa(image.Bytes), image.MediaType)
	}
	if retryAfterSecondsText != "" {
		fields = append(fields, "retry-after="+retryAfterSecondsText)
	}
	return strings.Join(fields, "\t")
}

// ImageTapeCheck checks every net-image record of a tape against the file
// below root, the folder a replay runs in. A replay with a changed or a
// missing image is refused before it starts.
func ImageTapeCheck(tape []byte, root string) error {
	var problems []string
	for _, line := range strings.Split(string(tape), "\n") {
		fields := strings.Split(line, "\t")
		if fields[0] != "net-image" {
			continue
		}
		if len(fields) != 5 {
			problems = append(problems, fmt.Sprintf("a net-image record has %d fields, want 5", len(fields)))
			continue
		}
		path, want := agenttrace.TapeUnescape(fields[1]), fields[2]
		_, image, err := ImageRead(root, path)
		switch {
		case err != nil:
			problems = append(problems, err.Error())
		case image.SHA256 != want:
			problems = append(problems, fmt.Sprintf("image %s has SHA-256 %s, the tape recorded %s", path, image.SHA256, want))
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}
