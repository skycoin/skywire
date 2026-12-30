package winupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/releasesig"
)

const testInstaller = "the installer"

// updaterFor serves a release with the given signed checksums and installer.
func updaterFor(t *testing.T, checksums, body string) *Updater {
	t.Helper()
	key, err := releasesig.KeyGenerate("test")
	require.NoError(t, err)
	signature, err := key.Sign([]byte(checksums))
	require.NoError(t, err)
	mux := http.NewServeMux()
	serve := func(path, content string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Write([]byte(content)) //nolint:errcheck,gosec
		})
	}
	serve("/latest/download/checksums.txt", checksums)
	serve("/latest/download/checksums.txt.sig", string(signature))
	serve("/download/v1.3.138/skywire-installer-v1.3.138-windows-amd64.msi", body)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &Updater{
		Version: "v1.3.137", Arch: "amd64", Dir: filepath.Join(t.TempDir(), "update"),
		ReleasesURL: srv.URL, Trusted: []*releasesig.PublicKey{key.Public()}, HTTP: srv.Client(),
		Start:     func(string) error { t.Error("the installer was started"); return nil },
		VisorStop: func() { t.Error("the visor was stopped") },
	}
}

// testChecksums is a checksums file as release.yml makes it, with CRLF ends.
func testChecksums() string {
	sum := sha256.Sum256([]byte(testInstaller))
	hash := hex.EncodeToString(sum[:])
	return hash + "  skywire-v1.3.138-linux-amd64.tar.xz\n" +
		"00" + hash[2:] + "  skywire-installer-v1.3.138-windows-386.msi\r\n" +
		hash + "  skywire-installer-v1.3.138-windows-amd64.msi\r\n"
}

func TestInstall(t *testing.T) {
	u := updaterFor(t, testChecksums(), testInstaller)
	stopped := make(chan struct{})
	u.Start = func(dir string) error {
		got, err := os.ReadFile(filepath.Join(dir, installerFile)) //nolint:gosec
		require.NoError(t, err)
		require.Equal(t, testInstaller, string(got))
		return nil
	}
	u.VisorStop = func() { close(stopped) }

	require.ErrorIs(t, u.Install(), ErrNoNewRelease, "nothing was checked yet")
	require.Equal(t, Status{Newest: "v1.3.138"}, u.Check(context.Background()))
	require.NoError(t, u.Install())
	require.ErrorIs(t, u.Install(), ErrRunning)
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the visor was not stopped")
	}
	s := u.Status()
	require.Equal(t, StepInstalling, s.Step)
	require.Equal(t, 100, s.Percent())
}

func TestInstallWrongHash(t *testing.T) {
	u := updaterFor(t, testChecksums(), "something else")
	require.Equal(t, "v1.3.138", u.Check(context.Background()).Newest)
	require.NoError(t, u.Install())
	require.Eventually(t, func() bool { return u.Status().Step == StepNone }, 10*time.Second, 10*time.Millisecond)
	require.Contains(t, u.Status().Err, ErrHash.Error())
	left, err := os.ReadDir(u.Dir)
	require.NoError(t, err)
	require.Empty(t, left)
}

func TestCheckUntrustedKey(t *testing.T) {
	u := updaterFor(t, testChecksums(), testInstaller)
	other, err := releasesig.KeyGenerate("test")
	require.NoError(t, err)
	u.Trusted = []*releasesig.PublicKey{other.Public()}
	s := u.Check(context.Background())
	require.Empty(t, s.Newest)
	require.Equal(t, releasesig.ErrBadSignature.Error(), s.CheckErr)
	require.ErrorIs(t, u.Install(), ErrNoNewRelease)
}

func TestCheckLastFailure(t *testing.T) {
	for code, failed := range map[string]bool{"0\r\n": false, "3010\r\n": false, "1603\r\n": true} {
		u := updaterFor(t, testChecksums(), testInstaller)
		require.NoError(t, os.MkdirAll(u.Dir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(u.Dir, resultFile), []byte(code), 0o600))
		require.Equal(t, failed, u.Check(context.Background()).Err != "", code)
	}
}

func TestReleaseNewer(t *testing.T) {
	for _, c := range []struct {
		release, version string
		newer            bool
	}{
		{"v1.3.138", "v1.3.137", true},
		{"v1.4.0", "v1.3.137", true},
		{"v1.3.100", "v1.3.99", true},
		{"v1.3.137", "v1.3.137", false},
		{"v1.3.136", "v1.3.137", false},
		{"v1.3.138", "v1.3.137-5-gabcdef0", true},
		{"v1.3.138", "v1.3.139-0.20261224120000-abcdef012345", false},
		{"v1.3.138", "unknown", false},
	} {
		require.Equal(t, c.newer, releaseNewer(c.release, c.version), "%s over %s", c.release, c.version)
	}
}

func TestCheckNotice(t *testing.T) {
	checksums := testChecksums() + strings.Repeat("0", 64) + "  dist/skywire-v1.3.138-darwin-arm64.pkg\n"
	u := updaterFor(t, checksums, testInstaller)
	u.NoticeSystem, u.Dir = "linux", ""
	require.Equal(t, Status{Newest: "v1.3.138"}, u.Check(context.Background()))
	require.ErrorIs(t, u.Install(), ErrNoNewRelease, "a notice installs nothing")

	u = updaterFor(t, checksums, testInstaller)
	u.NoticeSystem = "darwin"
	s := u.Check(context.Background())
	require.Empty(t, s.Newest)
	require.Contains(t, s.CheckErr, "no archive for darwin")
}

// TestCheckOutlivesPage checks for a release while the page that asked is being left.
func TestCheckOutlivesPage(t *testing.T) {
	asked := make(chan struct{}, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		if r.URL.Path != "/signed" {
			http.Redirect(w, r, "/signed?signature=long", http.StatusFound)
			return
		}
		// Ends the connection without an answer.
		panic(http.ErrAbortHandler)
	}))
	defer server.Close()
	u := &Updater{Version: "v1.0.0", ReleasesURL: server.URL, HTTP: server.Client()}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	status := u.Check(ctx)
	require.NotEmpty(t, asked, "a page that was left still gets its check")
	require.Equal(t, server.URL+"/latest/download/checksums.txt: EOF", status.CheckErr)
}
