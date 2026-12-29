package modelbackend

import (
	"strings"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
	agenttrace "github.com/skycoin/skycoin-cx-agents/agenttrace-go"
)

// FileWriteTapeFoldersMake makes the folders below spiffs of the files that
// tape says were written. A replay that writes files has no run client to make
// them. A folder it cannot make shows as a write the replay fails.
func FileWriteTapeFoldersMake(tape []byte, spiffs string) {
	for _, line := range strings.Split(string(tape), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 || fields[0] != "file-write" || fields[3] != "ok" {
			continue
		}
		if file, found := strings.CutPrefix(agenttrace.TapeUnescape(fields[1]), "/spiffs/"); found {
			_ = api.ParentFolderMake(spiffs, file)
		}
	}
}
