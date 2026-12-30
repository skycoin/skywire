//go:build !mobile

// Package visor pkg/visor/hypervisor_file_places.go c3-vis-core
package visor

import (
	"bytes"
	"cmp"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0magnet/sftp"

	"github.com/skycoin/skywire/pkg/visor/ui2"
)

const (
	// filePlacesWait is how long a drive that does not answer may hold up the list.
	filePlacesWait = 4 * time.Second
	// filePlacesMax bounds the mounts of one list.
	filePlacesMax = 24
	// androidSharedStorage is the storage of the phone's user that apps share.
	androidSharedStorage = "/storage/emulated/0"
)

// filePlacesFind asks for the start folder, the drives of Windows, and the storage and USB
// drives of the other systems. It needs nothing that an older visor does not answer.
func filePlacesFind(client *sftp.Client, wait time.Duration) []ui2.FilesPlace {
	start, err := client.RealPath(".")
	if err != nil {
		return nil
	}
	places := []ui2.FilesPlace{{Path: start, Start: true}}
	var paths []string
	if filePlacesWindows(start) {
		// A and B are floppy drives, which can be slow to say that they are empty.
		for drive := 'C'; drive <= 'Z'; drive++ {
			paths = append(paths, "/"+string(drive)+":/")
		}
	} else {
		paths = filePlacesMounts(filePlacesRead(client, "/proc/self/mounts"))
		if volumes, err := client.ReadDir("/Volumes"); err == nil {
			for _, volume := range volumes {
				paths = append(paths, path.Join("/Volumes", volume.Name()))
			}
		}
		paths = append([]string{androidSharedStorage}, paths...)
	}
	for _, at := range filePlacesFolders(client, paths[:min(len(paths), filePlacesMax)], wait) {
		places = append(places, ui2.FilesPlace{Path: at, Name: filePlaceName(at), Shared: at == androidSharedStorage})
	}
	return places
}

var filePlacesDrive = regexp.MustCompile(`^/[A-Za-z]:(/|$)`)

// filePlacesWindows reports whether an sftp path is one of Windows, such as /C:/Users.
func filePlacesWindows(at string) bool { return filePlacesDrive.MatchString(at) }

func filePlaceName(at string) string {
	if filePlacesWindows(at) {
		return strings.Trim(at, "/")
	}
	return path.Base(at)
}

func filePlacesRead(client *sftp.Client, at string) []byte {
	file, err := client.Open(at)
	if err != nil {
		return nil
	}
	defer file.Close()                                 //nolint:errcheck
	read, _ := io.ReadAll(io.LimitReader(file, 1<<20)) //nolint:errcheck
	return read
}

var filePlacesEscape = regexp.MustCompile(`\\[0-7]{3}`)

// filePlacesMounts lists the drives that a user connects from a Linux mount table.
// https://man7.org/linux/man-pages/man5/fstab.5.html has the escapes.
func filePlacesMounts(table []byte) []string {
	var found []string
	android := bytes.Contains(table, []byte(" /storage/emulated "))
	for _, line := range strings.Split(string(table), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		at := filePlacesEscape.ReplaceAllStringFunc(fields[1], func(octal string) string {
			char, _ := strconv.ParseUint(octal[1:], 8, 8) //nolint:errcheck // the pattern is octal
			return string([]byte{byte(char)})
		})
		first, rest, _ := strings.Cut(strings.TrimPrefix(at, "/"), "/")
		switch {
		case rest == "":
			continue
		case android:
			// The other mounts of /storage are the shared storage again.
			if first != "storage" || rest == "self" || strings.HasPrefix(rest, "emulated") {
				continue
			}
		case first != "mnt" && first != "media" && !strings.HasPrefix(at, "/run/media/"):
			continue
		}
		found = append(found, at)
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// filePlacesFolders returns the paths that are folders, in their order. A drive that does not
// answer within wait is left out.
func filePlacesFolders(client *sftp.Client, paths []string, wait time.Duration) []string {
	type answer struct {
		i      int
		folder bool
	}
	answers := make(chan answer, len(paths))
	for i, at := range paths {
		go func() {
			stat, err := client.Stat(at)
			answers <- answer{i, err == nil && stat.IsDir()}
		}()
	}
	timeout := time.After(wait)
	var found []int
	for range paths {
		select {
		case a := <-answers:
			if a.folder {
				found = append(found, a.i)
			}
			continue
		case <-timeout:
		}
		break
	}
	slices.SortFunc(found, cmp.Compare[int])
	folders := make([]string, len(found))
	for i, at := range found {
		folders[i] = paths[at]
	}
	return folders
}

// ui2FilesPlaces answers with the start folder and the drives that are connected now.
func (hv *Hypervisor) ui2FilesPlaces(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
	page := ui2.Files{PK: r.PathValue("pk"), User: strings.TrimSpace(r.URL.Query().Get("user")), Path: r.URL.Query().Get("path")}
	var places []ui2.FilesPlace
	err := hv.ui2FilesUse(ctx, page.User, func(session *fileSession) error {
		places = filePlacesFind(session.Client, filePlacesWait)
		return nil
	})
	if err != nil {
		// The page shows the same error in its own box.
		hv.logger.WithError(err).Debug("The places of the Files tab were not read.")
	}
	hv.render(w, r, ui2.FilesPlaces(page, places, true))
}
