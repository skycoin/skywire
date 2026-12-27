// Package cliskychat cmd/skywire-cli/commands/skychat/bridge_test.go c4-vis-cli
package cliskychat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/bridge"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestBridgeEnvFileToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.env")
	body := "# comment\nOTHER=1\nexport TG_BRIDGE_TOKEN=\"123:abc\"\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := bridgeEnvFileToken(path)
	if err != nil || got != "123:abc" {
		t.Fatalf("token %q, %v", got, err)
	}
}

func TestBridgeTelegramUnit(t *testing.T) {
	bridgeTelegramChat, bridgeTelegramGroup = -1001, "g1"
	defer func() { bridgeTelegramChat, bridgeTelegramGroup = 0, "" }()
	t.Setenv(bridgeTelegramTokenEnv, "123:must-not-appear")
	unit := bridgeTelegramUnit()
	for _, want := range []string{"EnvironmentFile=/etc/skywire/telegram-bridge.env", "--chat -1001 --group g1", "cli skychat bridge telegram"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "must-not-appear") {
		t.Error("unit contains the token")
	}
}

// bridgeFilesVisor is a visor whose skychat app holds attachments and gets
// a requested one on the next look.
type bridgeFilesVisor struct {
	visorapi.API
	mu        sync.Mutex
	held      map[string]string
	requested map[string]string
	posted    []string
	// filling is a file skychat is still receiving: served empty once, then whole.
	filling map[string]string
}

func (v *bridgeFilesVisor) ProfileGet() (visorapi.Profile, error) {
	return visorapi.Profile{}, nil
}

func (v *bridgeFilesVisor) SkychatHTTP(in visorapi.SkychatHTTPIn) (visorapi.SkychatHTTPOut, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case in.Path == "send-file":
		r, _ := http.NewRequest(http.MethodPost, "/send-file", bytes.NewReader(in.Body)) //nolint:errcheck,noctx
		r.Header = in.Headers
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			return visorapi.SkychatHTTPOut{Status: 400}, nil
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			return visorapi.SkychatHTTPOut{Status: 400}, nil
		}
		body, _ := io.ReadAll(file) //nolint:errcheck
		v.posted = append(v.posted, r.FormValue("group")+"/"+hdr.Filename+"="+string(body))
		return visorapi.SkychatHTTPOut{Status: 200, Body: []byte(`{"id":"abc","group":"g1"}`)}, nil
	case in.Path == "request-file":
		var req struct {
			PK     string `json:"pk"`
			FileID string `json:"file_id"`
		}
		_ = json.Unmarshal(in.Body, &req) //nolint:errcheck
		if body, ok := v.requested[req.FileID]; ok {
			v.held[req.FileID+".jpg"] = body
		}
		return visorapi.SkychatHTTPOut{Status: 204}, nil
	case strings.HasPrefix(in.Path, "files/"):
		if body, ok := v.filling[strings.TrimPrefix(in.Path, "files/")]; ok {
			delete(v.filling, strings.TrimPrefix(in.Path, "files/"))
			v.held[strings.TrimPrefix(in.Path, "files/")] = body
			return visorapi.SkychatHTTPOut{Status: 200}, nil
		}
		if body, ok := v.held[strings.TrimPrefix(in.Path, "files/")]; ok {
			return visorapi.SkychatHTTPOut{Status: 200, Body: []byte(body)}, nil
		}
		return visorapi.SkychatHTTPOut{Status: 404}, nil
	}
	return visorapi.SkychatHTTPOut{Status: 404}, nil
}

func TestBridgeGroupFiles(t *testing.T) {
	prev := bridgeFilePollInterval
	bridgeFilePollInterval = time.Millisecond
	defer func() { bridgeFilePollInterval = prev }()
	v := &bridgeFilesVisor{held: map[string]string{"own.png": "mine"}, requested: map[string]string{"f2": "theirs"}}
	g := &bridgeGroupRPC{groupID: "g1", api: v}

	path := filepath.Join(t.TempDir(), "media-1")
	if err := os.WriteFile(path, []byte("photo"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := g.FilePost(context.Background(), path, "tg-photo-x.jpg")
	if err != nil || id != "abc" || strings.Join(v.posted, "") != "g1/tg-photo-x.jpg=photo" {
		t.Fatalf("FilePost id %q err %v posted %v", id, err, v.posted)
	}

	var out bytes.Buffer
	if err := g.FileFetch(context.Background(), bridge.GroupFile{ID: "own", Name: "x.png"}, 100, &out); err != nil || out.String() != "mine" {
		t.Fatalf("held file %q, %v", out.String(), err)
	}
	out.Reset()
	pk := "03aaaaaaaa00000000000000000000000000000000000000000000000000bbbb"
	if err := g.FileFetch(context.Background(), bridge.GroupFile{ID: "f2", Name: "cat.jpg", SenderPK: pk}, 100, &out); err != nil || out.String() != "theirs" {
		t.Fatalf("requested file %q, %v", out.String(), err)
	}
	if err := g.FileFetch(context.Background(), bridge.GroupFile{ID: "own", Name: "x.png"}, 2, io.Discard); !errors.Is(err, bridge.ErrMediaTooLarge) {
		t.Fatalf("oversize fetch: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := g.FileFetch(ctx, bridge.GroupFile{ID: "gone", Name: "a.bin", SenderPK: pk}, 100, io.Discard); err == nil {
		t.Fatal("a file never received should time out")
	}
}

// TestBridgeFileFetchWaitsForWholeFile checks that a file still being received, served as an
// empty body, is not uploaded to Telegram.
func TestBridgeFileFetchWaitsForWholeFile(t *testing.T) {
	prev := bridgeFilePollInterval
	bridgeFilePollInterval = time.Millisecond
	defer func() { bridgeFilePollInterval = prev }()
	v := &bridgeFilesVisor{held: map[string]string{}, requested: map[string]string{}, filling: map[string]string{"shot.png": "pixels"}}
	g := &bridgeGroupRPC{groupID: "g1", api: v}
	pk := "03aaaaaaaa00000000000000000000000000000000000000000000000000bbbb"

	var out bytes.Buffer
	if err := g.FileFetch(context.Background(), bridge.GroupFile{ID: "shot", Name: "s.png", Size: 6, SenderPK: pk}, 100, &out); err != nil || out.String() != "pixels" {
		t.Fatalf("fetched %q, %v", out.String(), err)
	}
}

// bridgeProfileVisor answers ProfileFetch with err.
type bridgeProfileVisor struct {
	visorapi.API
	err error
}

func (v *bridgeProfileVisor) ProfileFetch(cipher.PubKey) (visorapi.Profile, error) {
	return visorapi.Profile{Name: "Ywena"}, v.err
}

func (v *bridgeProfileVisor) Close() error { return nil }

// TestBridgeProfileNameResetsDeadClient checks that a shut-down RPC conn is dropped so lookups
// redial, while an offline peer keeps the conn.
func TestBridgeProfileNameResetsDeadClient(t *testing.T) {
	key, _ := cipher.GenerateKeyPair()
	pk := key.Hex()
	offline := &bridgeProfileVisor{err: errors.New("peer offline")}
	g := &bridgeGroupRPC{groupID: "g1", api: offline}
	if _, err := g.ProfileName(context.Background(), pk); err == nil || g.api == nil {
		t.Fatalf("an offline peer dropped the client: err %v", err)
	}
	g.api = &bridgeProfileVisor{err: rpc.ErrShutdown}
	if _, err := g.ProfileName(context.Background(), pk); err == nil || g.api != nil {
		t.Fatalf("a shut-down connection was kept: err %v", err)
	}
}

// TestBridgeFileFetchOtherFileOfSameName checks that another file with the
// same plain name is not posted in place of the attachment.
func TestBridgeFileFetchOtherFileOfSameName(t *testing.T) {
	v := &bridgeFilesVisor{held: map[string]string{"cat.jpg": "another cat", "cat-f3.jpg": "cat"}, requested: map[string]string{}}
	g := &bridgeGroupRPC{groupID: "g1", api: v}
	var out bytes.Buffer
	if err := g.FileFetch(context.Background(), bridge.GroupFile{ID: "f3", Name: "cat.jpg", Size: 3}, 100, &out); err != nil || out.String() != "cat" {
		t.Fatalf("fetched %q, %v", out.String(), err)
	}
	delete(v.held, "cat-f3.jpg")
	out.Reset()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := g.FileFetch(ctx, bridge.GroupFile{ID: "f3", Name: "cat.jpg", Size: 3}, 100, &out); err == nil {
		t.Fatalf("took another file: %q", out.String())
	}
}
