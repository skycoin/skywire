//go:build !js

package commands

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const tetrisMatchTestDeadline = 60 * time.Second

// lockedText is a writer and the text it got.
type lockedText struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *lockedText) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *lockedText) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func tetrisMatchTestPort(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close() //nolint:errcheck
	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	return port
}

// tetrisMatchTestViewer connects a terminal to the screen on port.
func tetrisMatchTestViewer(t *testing.T, port string) (viewer net.Conn, drawn *lockedText) {
	require.Eventually(t, func() bool {
		var err error
		viewer, err = net.Dial("tcp", "127.0.0.1:"+port)
		return err == nil
	}, tetrisMatchTestDeadline, 10*time.Millisecond, "no screen")
	t.Cleanup(func() { viewer.Close() }) //nolint:errcheck,gosec
	drawn = &lockedText{}
	go io.Copy(drawn, viewer) //nolint:errcheck
	return viewer, drawn
}

func resultLines(text string) (results []string) {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, " ended by ") {
			results = append(results, line)
		}
	}
	return results
}

// TestTetrisMatchRun plays a match between two apps in this process, as two
// visors with a port forward between them do. Both log the same result. A
// terminal that connects gets the whole screen, and its Esc ends only the view.
func TestTetrisMatchRun(t *testing.T) {
	require.NoError(t, tcellLibraryRegister())
	matchPort := tetrisMatchTestPort(t)
	type matchPlayer struct {
		screenPort string
		logged     *lockedText
		ended      chan error
	}
	players := map[string]*matchPlayer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, role := range []string{"host", "guest"} {
		player := &matchPlayer{screenPort: tetrisMatchTestPort(t), logged: &lockedText{}, ended: make(chan error, 1)}
		players[role] = player
		workDir := t.TempDir()
		args := []string{"++match=" + role, "++port=" + matchPort, "++screen-port=" + player.screenPort, "++seed=11", "++player=auto", "++move-milliseconds=5"}
		go func() { player.ended <- tetrisMatchRun(ctx, args, workDir, player.logged, player.logged) }()
	}
	host, guest := players["host"], players["guest"]
	for _, player := range players {
		require.Eventually(t, func() bool { return len(resultLines(player.logged.String())) == 1 }, tetrisMatchTestDeadline, 10*time.Millisecond, "no result")
	}
	require.Equal(t, resultLines(host.logged.String()), resultLines(guest.logged.String()))
	require.Contains(t, host.logged.String(), "match 11 ended by score, ")

	for range 2 {
		viewer, drawn := tetrisMatchTestViewer(t, host.screenPort)
		require.Eventually(t, func() bool {
			return strings.Contains(drawn.String(), "other player") && strings.Contains(drawn.String(), "Enter for a new match")
		}, tetrisMatchTestDeadline, 10*time.Millisecond, "the screen was not drawn")
		viewer.Close() //nolint:errcheck,gosec
	}
	// Esc ends the view. The app stays and shows its screen to the next one.
	viewer, err := net.Dial("tcp", "127.0.0.1:"+host.screenPort)
	require.NoError(t, err)
	defer viewer.Close() //nolint:errcheck
	_, err = viewer.Write([]byte("\x1b"))
	require.NoError(t, err)
	require.NoError(t, viewer.SetReadDeadline(time.Now().Add(tetrisMatchTestDeadline)))
	_, err = io.Copy(io.Discard, viewer)
	require.NoError(t, err, "Esc did not end the view")
	_, drawn := tetrisMatchTestViewer(t, host.screenPort)
	require.Eventually(t, func() bool { return strings.Contains(drawn.String(), "other player") }, tetrisMatchTestDeadline, 10*time.Millisecond, "no game after Esc")
	cancel()
	for _, player := range players {
		select {
		case err := <-player.ended:
			require.NoError(t, err)
		case <-time.After(tetrisMatchTestDeadline):
			require.FailNow(t, "the app did not end")
		}
	}
}

// TestTetrisMatchRunRefused reports a taken screen port and wrong args.
func TestTetrisMatchRunRefused(t *testing.T) {
	require.NoError(t, tcellLibraryRegister())
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close() //nolint:errcheck
	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	logged := &lockedText{}
	require.ErrorContains(t, tetrisMatchRun(context.Background(), []string{"++match=host", "++screen-port=" + port}, t.TempDir(), logged, logged), "the screen of cx-tetris")
	require.ErrorContains(t, tetrisMatchRun(context.Background(), []string{"++screen-port=0"}, t.TempDir(), logged, logged), "exited with code 1")
	require.Contains(t, logged.String(), "++match must be host or guest")
}
