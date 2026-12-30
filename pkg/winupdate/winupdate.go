// Package winupdate pkg/winupdate/winupdate.go c3-vis-update
//
// Package winupdate updates a Skywire installed from the Windows installer.
// It finds a newer release, downloads its installer, checks it against the
// signed checksums of that release and starts it. On other systems it only
// finds the newer release, see NoticeNew.
package winupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/releasesig"
)

const (
	// ReleasesURL is where the releases are downloaded from.
	ReleasesURL = "https://github.com/skycoin/skywire/releases"

	checksumsSizeMax = 1 << 20
	installerSizeMax = 1 << 30

	checkTimeout    = 30 * time.Second
	downloadTimeout = 2 * time.Hour
	checkEvery      = time.Hour
	checkRetryEvery = 5 * time.Minute

	installerFile = "skywire-installer.msi"
	resultFile    = "result.txt"
)

// Errors shown to the user.
var (
	ErrNoNewRelease = errors.New("no newer version is available")
	ErrRunning      = errors.New("an update is already running")
	ErrHash         = errors.New("the downloaded installer does not match the signed checksum")
)

// Step is what a started update is doing.
type Step string

// The steps of an update, in order.
const (
	StepNone        Step = ""
	StepDownloading Step = "downloading"
	StepInstalling  Step = "installing"
)

// Status is what is known about newer releases and the running update.
type Status struct {
	Newest   string // the newer release, or "" when there is none
	Step     Step
	Received int64 // bytes of the installer downloaded so far
	Size     int64 // size of the installer, or 0 when not known
	CheckErr string
	Err      string // why the last update failed
}

// Percent is how much of the installer is downloaded.
func (s Status) Percent() int {
	if s.Size <= 0 {
		return 0
	}
	return int(min(s.Received*100/s.Size, 100))
}

// installer is one installer named in the signed checksums of a release.
type installer struct {
	release string
	name    string
	sha256  string
}

// Updater checks for newer releases and installs them. Set the exported
// fields before the first call.
type Updater struct {
	Version     string // the running version
	Arch        string // GOARCH of the running build
	Dir         string // where the installer is kept, writable only by administrators
	ReleasesURL string
	Trusted     []*releasesig.PublicKey
	HTTP        *http.Client
	Start       func(dir string) error // runs the installer kept in dir
	VisorStop   func()                 // stops the visor after Start

	// NoticeSystem, when set, is the GOOS to find newer releases for, without
	// installing them. Arch, Dir, Start and VisorStop are not used then.
	NoticeSystem string

	mu      sync.Mutex
	status  Status
	found   installer
	checked time.Time
}

// Status returns the current status.
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status
}

// Check looks for a newer release, at most once an hour, and returns the
// status.
func (u *Updater) Check(ctx context.Context) Status {
	u.mu.Lock()
	every := checkEvery
	if u.status.CheckErr != "" {
		every = checkRetryEvery
	}
	due := u.status.Step == StepNone && (u.checked.IsZero() || time.Since(u.checked) >= every)
	first := u.checked.IsZero()
	if due {
		u.checked = time.Now()
	}
	u.mu.Unlock()
	if !due {
		return u.Status()
	}

	// Leaving the page must not end the check, or the next page shows an error for minutes.
	found, err := u.newest(context.WithoutCancel(ctx))
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.status.Step != StepNone {
		return u.status
	}
	if first && u.NoticeSystem == "" {
		u.status.Err = u.lastFailure()
	}
	if err != nil {
		u.status.CheckErr = err.Error()
		return u.status
	}
	u.status.CheckErr, u.status.Newest, u.found = "", "", installer{}
	if releaseNewer(found.release, u.Version) {
		u.status.Newest, u.found = found.release, found
	}
	return u.status
}

// Install downloads and starts the installer of the newer release in the
// background. Status reports how far it is.
func (u *Updater) Install() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.status.Step != StepNone {
		return ErrRunning
	}
	if u.found.name == "" {
		return ErrNoNewRelease
	}
	u.status.Step, u.status.Err, u.status.Received, u.status.Size = StepDownloading, "", 0, 0
	go u.install(u.found)
	return nil
}

func (u *Updater) install(found installer) {
	ctx, cancel := context.WithTimeout(context.Background(), downloadTimeout)
	defer cancel()
	err := u.download(ctx, found)
	if err == nil {
		u.mu.Lock()
		u.status.Step = StepInstalling
		u.mu.Unlock()
		err = u.Start(u.Dir)
	}
	if err != nil {
		u.mu.Lock()
		u.status.Step, u.status.Err = StepNone, err.Error()
		u.mu.Unlock()
		return
	}
	u.VisorStop()
}

// newest reads the signed checksums of the newest release and returns the
// installer for this machine.
func (u *Updater) newest(ctx context.Context) (installer, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	base := u.ReleasesURL + "/latest/download/checksums.txt"
	checksums, err := u.fetch(ctx, base)
	if err != nil {
		return installer{}, err
	}
	signature, err := u.fetch(ctx, base+".sig")
	if err != nil {
		return installer{}, err
	}
	if _, err := releasesig.Verify(checksums, signature, u.Trusted); err != nil {
		return installer{}, err
	}
	if u.NoticeSystem != "" {
		return releaseOf(string(checksums), u.NoticeSystem)
	}
	return installerOf(string(checksums), u.Arch)
}

func (u *Updater) fetch(ctx context.Context, url string) ([]byte, error) {
	resp, err := u.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck
	return io.ReadAll(io.LimitReader(resp.Body, checksumsSizeMax))
}

func (u *Updater) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := u.HTTP.Do(req)
	if failed, ok := errors.AsType[*neturl.Error](err); ok {
		// Its text has the long signed address that GitHub redirects to.
		return nil, fmt.Errorf("%s: %w", url, failed.Err)
	}
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return resp, nil
}

// download saves the installer in Dir. It gets its final name only after its
// hash matched.
func (u *Updater) download(ctx context.Context, found installer) error {
	if err := os.MkdirAll(u.Dir, 0o700); err != nil {
		return err
	}
	resp, err := u.get(ctx, u.ReleasesURL+"/download/"+found.release+"/"+found.name)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck
	u.mu.Lock()
	u.status.Size = resp.ContentLength
	u.mu.Unlock()

	part := filepath.Join(u.Dir, installerFile+".part")
	file, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //nolint:gosec
	if err != nil {
		return err
	}
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, sum, receivedCounter{u}), io.LimitReader(resp.Body, installerSizeMax))
	err = errors.Join(err, file.Close())
	if err == nil && !strings.EqualFold(hex.EncodeToString(sum.Sum(nil)), found.sha256) {
		err = ErrHash
	}
	if err != nil {
		return errors.Join(err, os.Remove(part))
	}
	return os.Rename(part, filepath.Join(u.Dir, installerFile))
}

// receivedCounter counts the bytes written to it as downloaded.
type receivedCounter struct{ u *Updater }

func (c receivedCounter) Write(p []byte) (int, error) {
	c.u.mu.Lock()
	c.u.status.Received += int64(len(p))
	c.u.mu.Unlock()
	return len(p), nil
}

// lastFailure reads the exit code install.cmd left behind. 1641 and 3010 are
// successes that want a reboot.
// https://learn.microsoft.com/windows/win32/msi/error-codes
func (u *Updater) lastFailure() string {
	raw, err := os.ReadFile(filepath.Join(u.Dir, resultFile))
	if err != nil {
		return ""
	}
	switch code := strings.TrimSpace(string(raw)); code {
	case "", "0", "1641", "3010":
		return ""
	default:
		return fmt.Sprintf("the installer failed with code %s, see %s", code, filepath.Join(u.Dir, "install.log"))
	}
}

var installerLine = regexp.MustCompile(`^([0-9A-Fa-f]{64}) [ *](skywire-installer-(v\d+\.\d+\.\d+)-windows-([a-z0-9]+)\.msi)$`)

// installerOf finds the installer for arch in a checksums file.
func installerOf(checksums, arch string) (installer, error) {
	for line := range strings.Lines(checksums) {
		m := installerLine.FindStringSubmatch(strings.TrimSpace(line))
		if m != nil && m[4] == arch {
			return installer{release: m[3], name: m[2], sha256: m[1]}, nil
		}
	}
	return installer{}, fmt.Errorf("the newest release has no Windows installer for %s", arch)
}

var releaseNumbers = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)`)

// releaseNewer reports whether release is newer than version. Only the three
// numbers count, as Windows Installer compares them.
func releaseNewer(release, version string) bool {
	a, b := releaseNumbers.FindStringSubmatch(release), releaseNumbers.FindStringSubmatch(version)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i < len(a); i++ {
		x, errX := strconv.Atoi(a[i])
		y, errY := strconv.Atoi(b[i])
		if errX != nil || errY != nil {
			return false
		}
		if x != y {
			return x > y
		}
	}
	return false
}
