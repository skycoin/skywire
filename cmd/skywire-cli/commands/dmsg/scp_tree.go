// Package clidmsg cmd/skywire-cli/commands/dmsg/scp_tree.go c4-vis-cli
package clidmsg

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgscp"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/util/rpcutil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// scpCopy is what the arguments ask for. The sources are on one side and dst is
// on the other.
type scpCopy struct {
	direction scpDirection
	peerPK    cipher.PubKey
	// scheme is the transport written in front of the visor, if any.
	scheme  string
	sources []string
	dst     string
}

// scpCopyParse sorts the arguments, whose visor names are keys already.
func scpCopyParse(sources []string, dst string) (scpCopy, error) {
	var c scpCopy
	for i, src := range sources {
		srcScheme, srcRest := internal.SplitTargetScheme(src)
		dstScheme, dstRest := internal.SplitTargetScheme(dst)
		direction, pk, remotePath, localPath, err := classifyArgs(srcRest, dstRest)
		if err != nil {
			return c, err
		}
		scheme, source, target := srcScheme, remotePath, localPath
		if direction == scpDirUpload {
			scheme, source, target = dstScheme, localPath, remotePath
		}
		if i > 0 && (direction != c.direction || pk != c.peerPK || scheme != c.scheme) {
			return c, errors.New("scp: all sources must be on the same visor, or all on this side")
		}
		c.direction, c.peerPK, c.scheme, c.dst = direction, pk, scheme, target
		c.sources = append(c.sources, source)
	}
	return c, nil
}

// treeNeeded reports whether it takes more than the copy of one named file.
func (c scpCopy) treeNeeded(recursive bool) bool {
	if recursive || len(c.sources) != 1 {
		return true
	}
	if !dmsgscp.PatternWild(c.sources[0]) {
		return false
	}
	if c.direction == scpDirUpload {
		// The shell expands these but on Windows, where it is left to us.
		_, err := os.Stat(c.sources[0])
		return err != nil
	}
	return true
}

// scpPathAbs makes a local path absolute, for a visor in another folder. What
// ends in a slash or a dot keeps it, as that has a meaning of its own.
func scpPathAbs(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	slashed := filepath.ToSlash(p)
	switch {
	case slashed == "." || strings.HasSuffix(slashed, "/."):
		return abs + string(filepath.Separator) + ".", nil
	case strings.HasSuffix(slashed, "/") && !os.IsPathSeparator(abs[len(abs)-1]):
		return abs + string(filepath.Separator), nil
	}
	return abs, nil
}

// scpTreeVisor has the local visor do the copy.
func scpTreeVisor(cmd *cobra.Command, transport string, c scpCopy) error {
	req := visorapi.VisorSCPTreeRequest{
		ID:          rand.Text(),
		RemotePK:    c.peerPK,
		Port:        scpPort,
		Direction:   visorapi.VisorSCPUpload,
		Transport:   transport,
		Timeout:     scpTimeout,
		Sources:     c.sources,
		Destination: c.dst,
		Recursive:   scpRecursive,
	}
	var err error
	if c.direction == scpDirDownload {
		req.Direction = visorapi.VisorSCPDownload
		if req.Destination, err = scpPathAbs(c.dst); err != nil {
			return err
		}
	} else {
		req.Sources = make([]string, len(c.sources))
		for i, source := range c.sources {
			if req.Sources[i], err = scpPathAbs(source); err != nil {
				return err
			}
		}
	}
	var res *visorapi.VisorSCPTreeResult
	err = visorSCPRun(cmd, req.ID, func(rc visorapi.API) error {
		var err error
		res, err = rc.VisorSCPTree(req)
		return err
	})
	if err != nil {
		if rpcutil.MethodMissing(err) {
			return errors.New("scp: the running visor is older than this command and copies single files only. Restart it")
		}
		return fmt.Errorf("VisorSCP (%s): %w", transport, err)
	}
	return scpTreeReport(c.direction, dmsgscp.TreeResult(*res))
}

// scpTreeStandalone copies over a dmsg client of this process.
func scpTreeStandalone(ctx context.Context, dmsgC *dmsg.Client, c scpCopy) error {
	tree := &dmsgscp.Tree{
		Dial: func(ctx context.Context) (net.Conn, error) {
			ctx, cancel := context.WithTimeout(ctx, scpTimeout)
			defer cancel()
			return dmsgC.DialStream(ctx, dmsg.Addr{PK: c.peerPK, Port: scpPort})
		},
		Remote:    c.peerPK,
		Idle:      scpTimeout,
		Recursive: scpRecursive,
	}
	stopProgress := scpProgressStart(func() (dmsgscp.TreeProgress, error) { return tree.Progress(), nil })
	run := tree.Upload
	if c.direction == scpDirDownload {
		run = tree.Download
	}
	res, err := run(ctx, c.sources, c.dst)
	stopProgress()
	if err != nil {
		return err
	}
	return scpTreeReport(c.direction, res)
}

// scpTreeReport tells what was copied and what was not.
func scpTreeReport(direction scpDirection, res dmsgscp.TreeResult) error {
	for _, p := range res.Skipped {
		cmdutil.Eprintf("skipped, not a plain file or folder: %s\n", p)
	}
	for _, p := range res.Failed {
		cmdutil.Eprintf("not copied: %s\n", p)
	}
	done := "uploaded"
	if direction == scpDirDownload {
		done = "downloaded"
	}
	files := "files"
	if res.Files == 1 {
		files = "file"
	}
	cmdutil.Eprintf("%s %d %s, %s\n", done, res.Files, files, humanBytes(uint64(res.Bytes))) //nolint:gosec
	if len(res.Failed) > 0 {
		return fmt.Errorf("scp: %d not copied", len(res.Failed))
	}
	return nil
}

// visorSCPRun runs a copy in the local visor, shows its progress and stops it
// on Ctrl-C.
func visorSCPRun(cmd *cobra.Command, id string, run func(rc visorapi.API) error) error {
	// A copy outlasts the RPC timeout, and the visor bounds it. The timeout is
	// a global, so other commands of this process get it back.
	prevTimeout := clirpc.Timeout
	clirpc.Timeout = 0
	defer func() { clirpc.Timeout = prevTimeout }()
	rc, err := clirpc.Client(cmd.Flags())
	if err != nil {
		return fmt.Errorf("VisorSCP RPC client: %w: %w", errVisorUnreachable, err)
	}
	// Quiet, as a write to a pipe that the same Ctrl-C closed would end this
	// process before it tells the visor to stop.
	quiet := logging.New()
	quiet.SetOutput(io.Discard)
	ctx, cancel := cmdutil.SignalContext(cmd.Context(), quiet)
	defer cancel()
	stopProgress := scpProgressStart(func() (dmsgscp.TreeProgress, error) {
		p, err := rc.VisorSCPProgress(id)
		if err != nil {
			return dmsgscp.TreeProgress{}, err
		}
		return dmsgscp.TreeProgress(*p), nil
	})
	defer stopProgress()
	return visorSCPInterruptible(ctx, id, func() error { return run(rc) }, rc.VisorSCPCancel)
}
