package agentserver

import (
	"strings"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
)

// imagesCheck checks the images of a message: /spiffs/ paths that ++image-paths
// can carry, so without commas. The files are read when the agent posts
// its request, which names them.
func imagesCheck(images []string) error {
	for _, image := range images {
		if !strings.HasPrefix(image, "/spiffs/") || strings.ContainsAny(image, ",\t\n\r\\") || strings.Contains(image, "/../") || strings.HasSuffix(image, "/..") {
			return api.ErrorMake(api.CodeRequestInvalid, "image %q is not a /spiffs/ path without commas and .. parts", image)
		}
	}
	return nil
}
