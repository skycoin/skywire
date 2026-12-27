// Package commands cmd/apps/skychat/commands/filexfer.go c4-app-chat
//
// File sharing for skychat (Telegram-style: a file is a message in the
// conversation). The bytes ride pkg/skychat/xfer over a skywire stream (skynet
// or dmsg — same port on both, skyenv.SkychatFilePort), OUT OF BAND from the
// chat-message conn so a large transfer never blocks chat. The offer + result
// surface as a chatEvent (file_* fields) into the same SSE/history stream as
// text messages, so a UI renders it inline like any other message.
//
// Auto-accept policy (operator decision): once you've ESTABLISHED a chat with a
// peer (a live conn, or a message of yours in the stored conversation) or you
// share a GROUP, inbound files are accepted automatically — no per-file prompt.
// Files from a peer you've never talked to are held until asked for. Everything
// is encrypted by the skywire transport; nothing touches the clearnet.
package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/disintegration/imaging"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/skychat/history"
	"github.com/skycoin/skywire/pkg/skychat/privacy"
	"github.com/skycoin/skywire/pkg/skychat/xfer"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// fileMgr is the process-wide file-transfer manager, initialized by startFileXfer.
// fileMgrCtx is the context its listeners serve under.
var (
	fileMgr    *xfer.Manager
	fileMgrCtx context.Context
	fileMgrMu  sync.Mutex
)

// downloadsDir returns (and creates) the directory received files are saved to:
// <work-dir>/skychat-downloads, matching where the history DB lives.
func downloadsDir() (string, error) {
	workDir := ""
	if appCl != nil {
		workDir = appCl.Config().ProcWorkDir
	}
	if workDir == "" {
		workDir = skyenv.LocalPath
	}
	dir := filepath.Join(workDir, "skychat-downloads")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	return dir, nil
}

// isEstablishedPeer reports whether we've already established a chat with pk (a
// live conn exists) — the "already established a chat" half of the auto-accept
// policy. Group membership is handled by the group path (filexfer_group.go).
func isEstablishedPeer(pk cipher.PubKey) bool {
	return chatCtrl != nil && chatCtrl.Connected(pk)
}

// writtenToScan bounds how far back haveWrittenTo looks in a conversation.
const writtenToScan = 200

// haveWrittenTo reports whether the stored conversation with pk holds a
// message of ours. Two phones seldom keep a chat conn open between messages.
func haveWrittenTo(pk cipher.PubKey) bool {
	if historyStore == nil {
		return false
	}
	msgs, err := historyStore.ListByPeer(pk.Hex(), writtenToScan)
	if err != nil {
		return false
	}
	for i := range msgs {
		if msgs[i].Outgoing {
			return true
		}
	}
	return false
}

// fileDialFunc opens a fresh transfer stream to peer on the file port, trying
// skynet first (on-mesh, IP-anonymous) then dmsg — the same preference order as
// the chat conn. It always uses SkychatFilePort on both networks.
func fileDialFunc(ctx context.Context, peer cipher.PubKey, port uint16) (net.Conn, error) {
	if appCl == nil {
		return nil, fmt.Errorf("skychat: app client not initialized")
	}
	// A peer on this LAN gets the direct link first, as SkyMail does (#6179):
	// a file between two phones on one Wi-Fi went through the internet (#141).
	if conn, err := fileDialLocal(ctx, peer, port); err == nil {
		return conn, nil
	}
	conn, _, err := appnet.DialWithFallback(ctx,
		func(_ context.Context, addr appnet.Addr) (net.Conn, error) { return appCl.Dial(addr) },
		peer, routing.Port(port), appnet.TypeSkynet, appnet.TypeDmsg)
	return conn, err
}

// fileDialLocal takes only a direct link to peer on the local network. The
// visor answers at once for a peer it knows is not local.
func fileDialLocal(ctx context.Context, peer cipher.PubKey, port uint16) (net.Conn, error) {
	type result struct {
		c   net.Conn
		err error
	}
	ch := make(chan result, 1)
	go func() {
		addr := appnet.Addr{Net: appnet.TypeSkynet, PubKey: peer, Port: routing.Port(port)}
		c, err := appCl.DialWithOptions(addr, appserver.DialOptionsReq{Local: true})
		ch <- result{c, err}
	}()
	select {
	case r := <-ch:
		return r.c, r.err
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.c != nil {
				_ = r.c.Close() //nolint:errcheck
			}
		}()
		return nil, ctx.Err()
	}
}

// acceptInbound implements the auto-accept policy and picks the save path. It
// returns a file handle under the downloads dir plus whether to accept.
func acceptInbound(from cipher.PubKey, offer xfer.Offer) (io.WriteCloser, bool) {
	// Group files: accepted when we share the offered group. 1:1 files: accepted
	// when a chat is already established with the sender.
	//
	// A CHANNEL is the exception: nothing is accepted there unless this visor
	// asked for it by file id. Sharing a group is consent to receive what its
	// members send; subscribing to a broadcast channel is not, because the
	// relationship is one-way and the audience is unbounded — one admin
	// deciding to attach a 2 GB file would otherwise land it on every
	// subscriber's disk at once. So a channel's files are references until
	// somebody opens one. See sendFileToVisorGroup, which already publishes
	// only the reference; this is the receiving half of the same rule, and it
	// holds even against an admin that pushes anyway.
	// Nothing from a blocked peer, in a group or not. A 1:1 file from a peer
	// still waiting as a request is declined until they are accepted.
	verdict := inboundVerdict(from.Hex())
	if verdict == privacy.Reject {
		appLog("skychat: declining file %q from blocked %s", offer.Name, from)
		return nil, false
	}
	if offer.ID == "" || fileIDForPath(offer.ID) != offer.ID {
		appLog("skychat: declining a file with a malformed id from %s", from)
		return nil, false
	}
	accept := false
	switch {
	case offer.Group != "":
		accept = isGroupMember(offer.Group, from) && !isChannelGroup(offer.Group)
	default:
		// Someone accepted, named or written to is known whether or not a chat conn is open.
		known := isEstablishedPeer(from) || privacyStore.Accepted(from.Hex()) ||
			(contactStore != nil && contactStore.Name(from.Hex()) != "") || haveWrittenTo(from)
		accept = known && verdict == privacy.Allow
	}
	// A file we explicitly requested (backfill) is accepted even from a peer we
	// haven't otherwise established a chat with — we asked for it. This is also
	// the only door a channel's files come through.
	if !accept && isRequestedFile(offer.ID, from) {
		accept = true
	}
	if !accept && offer.Group == "" {
		// A file over the limit is refused rather than held, since asking
		// for it later would only be refused.
		if fileTooLarge(offer.Size) {
			return fileRefuse(from, offer, fileStatusRefusedSize, verdict == privacy.Request), false
		}
		// Not taken, but not lost either: a first contact's voice note, or a
		// sender still waiting as a request, is shown and can be asked for.
		appLog("skychat: holding file %q from %s until it is asked for", offer.Name, from)
		holdInbound(from, offer, verdict == privacy.Request)
		return xfer.Held, false
	}
	if !accept {
		appLog("skychat: declining unrequested file %q from %s", offer.Name, from)
		return nil, false
	}
	if fileTooLarge(offer.Size) {
		return fileRefuse(from, offer, fileStatusRefusedSize, false), false
	}
	dir, err := downloadsDir()
	if err != nil {
		appLog("skychat: downloads dir: %v", err)
		return nil, false
	}
	dst := inboundPathNew(dir, offer)
	if !fileQuotaReserve(dir, dst, offer.Size) {
		return fileRefuse(from, offer, fileStatusRefusedFull, false), false
	}
	f, err := os.Create(dst) //nolint:gosec // dst is sanitized by safeFileName + rooted in downloadsDir
	if err != nil {
		fileQuotaRelease(dst)
		appLog("skychat: create download %q: %v", dst, err)
		return nil, false
	}
	inboundPaths.Store(inboundFile{from, offer.ID}, dst)
	return &namedFile{File: f, path: dst}, true
}

// inboundFile names one transfer to this visor.
type inboundFile struct {
	from cipher.PubKey
	id   string
}

// inboundPaths maps a running inbound transfer to the path it is saved at.
var inboundPaths sync.Map

// inboundPathNew is where an offered file is saved: under its own name, or with
// the transfer id added when another file has that name.
func inboundPathNew(dir string, offer xfer.Offer) string {
	dst := filepath.Join(dir, safeFileName(offer.Name, offer.ID))
	if _, err := os.Lstat(dst); os.IsNotExist(err) && !fileQuotaReserved(dst) {
		return dst
	}
	return filepath.Join(dir, receivedCopyName(offer.Name, offer.ID))
}

// receivedCopyName is safeFileName with the transfer id before the extension.
func receivedCopyName(name, id string) string {
	name = safeFileName(name, id)
	ext := filepath.Ext(name)
	return strings.TrimSuffix(name, ext) + "-" + fileIDForPath(id) + ext
}

// fileStatusHeld marks a 1:1 file the receiver did not take but keeps a
// reference to, so the user can ask its sender for it (/request-file).
const fileStatusHeld = "held"

// holdInbound shows and stores a file that was offered but not taken, as a
// message naming it and its sender, so it arrives like a text would: in the
// conversation, or in the sender's request while they wait to be accepted.
func holdInbound(from cipher.PubKey, offer xfer.Offer, request bool) {
	peer := from.Hex()
	text := fmt.Sprintf("📎 %s (%s)", offer.Name, humanSize(offer.Size))
	if hub != nil {
		hub.publishEvent(chatEvent{
			ID: offer.ID, TS: time.Now().UTC(), Channel: channelDM, Dir: "in", From: peer, Text: text,
			FileID: offer.ID, FileName: offer.Name, FileSize: offer.Size, FileStatus: fileStatusHeld, Request: request,
		})
	}
	persistMessage(history.Message{
		Peer: peer, From: peer, Text: text, Timestamp: time.Now().UTC(), ID: offer.ID,
		FileID: offer.ID, FileName: offer.Name, FileSize: offer.Size, FileStatus: fileStatusHeld,
	})
	desc := notifPreview("📎 " + fileKindLabel(offer.Name, offer.MIME) + ": " + offer.Name)
	if request {
		notifyOSInboundThread(peer, peer, "Message request", displayName(peer)+": "+desc)
	} else {
		notifyOSInboundThread(peer, peer, displayName(peer), desc)
	}
}

// safeFileName reduces an offered name to a base name with no path separators or
// traversal, falling back to the transfer id when the name is empty or unsafe.
// It strips BOTH separators regardless of host OS so a Windows-style name from a
// peer ("..\\..\\evil.exe") is sanitized on a Linux host and vice-versa.
func safeFileName(name, id string) string {
	// Normalize both separators, then keep only the last path component.
	name = strings.ReplaceAll(name, `\`, "/")
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimLeft(name, ".")
	if name == "" || strings.Contains(name, "..") {
		name = "file-" + fileIDForPath(id)
	}
	return name
}

// sentCopyName is the collision-free on-disk name for the sender's kept copy
// of an outbound file: the transfer's unique id plus the original extension
// (e.g. "a1b2c3d4e5f60718.png"). The original name is preserved separately for
// display (chatEvent/history FileName) and for the download filename; the
// id-based name only exists so a sent file never clobbers a same-named
// received file or another send. Always safeFileName-idempotent (a hex id + a
// separator-free extension), so /files/ and /thumb/ resolve it unchanged.
func sentCopyName(offer xfer.Offer) string {
	return fileIDForPath(offer.ID) + filepath.Ext(offer.Name)
}

// copyFile copies src to dst (created/truncated).
func copyFile(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec // UI/operator-supplied local source
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }() //nolint:errcheck
	out, err := os.Create(dst)        //nolint:gosec // dst rooted in downloadsDir
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close() //nolint:errcheck
		return err
	}
	return out.Close()
}

// saveSentCopy keeps a served copy of an outbound file under the downloads dir
// (named by sentCopyName) so the sender's own UI and /history can render a
// thumbnail — the receiver already saves its own copy. DM sends only; the
// caller skips groups.
func saveSentCopy(srcPath string, offer xfer.Offer) error {
	dir, err := downloadsDir()
	if err != nil {
		return err
	}
	return copyFile(srcPath, filepath.Join(dir, sentCopyName(offer)))
}

// sentCopyURL is the /files/ URL of the copy saveSentCopy kept for a DM send,
// or "" when there is no copy to serve (it is best-effort, and the group path
// never keeps one). The browser renders its own sends optimistically from a
// blob: URL, which dies with the page; handing back this URL is what lets a
// sent image, voice message or video message still render after a reload.
// srcPath — not the client-supplied name — decides the extension, because
// that is what sendFile passes to the offer and hence to sentCopyName.
func sentCopyURL(id, srcPath string) string {
	if id == "" {
		return ""
	}
	base := sentCopyName(xfer.Offer{ID: id, Name: filepath.Base(srcPath)})
	dir, err := downloadsDir()
	if err != nil {
		return ""
	}
	if _, serr := os.Stat(filepath.Join(dir, base)); serr != nil {
		return ""
	}
	return "/files/" + base
}

// onXferDone surfaces a completed transfer (either direction) as a chatEvent and
// logs the result. It runs on the xfer manager's goroutine.
func onXferDone(dir xfer.Direction, peer cipher.PubKey, offer xfer.Offer, err error) {
	// A re-send on a peer's request carries a file this visor already shows in
	// its own message (DM or group). Recording it again made a second bubble.
	if dir == xfer.Outgoing && fileResendActive(offer.ID, peer) {
		if err != nil {
			appLog("skychat: re-send of %s to %s failed: %v", offer.Name, peer, err)
		} else {
			appLog("skychat: re-sent %s to %s (%s)", offer.Name, peer, humanSize(offer.Size))
		}
		return
	}
	ev := chatEvent{
		ID:       offer.ID,
		Channel:  channelDM,
		FileID:   offer.ID,
		FileName: offer.Name,
		FileSize: offer.Size,
	}
	if offer.Group != "" {
		ev.Channel = channelGroup
		ev.GroupID = offer.Group
	}
	var wasRequested bool
	switch dir {
	case xfer.Incoming:
		ev.Dir = "in"
		ev.From = peer.Hex()
		wasRequested = isRequestedFile(offer.ID, peer)
		saved, tracked := inboundPaths.LoadAndDelete(inboundFile{peer, offer.ID})
		clearRequestedFile(offer.ID) // fulfilled (or terminal) — drop the pending request
		if err != nil {
			ev.FileStatus = "failed"
			ev.Text = fmt.Sprintf("📎 %s — receive failed: %v", offer.Name, err)
		} else {
			ev.FileStatus = "received"
			ev.Text = fmt.Sprintf("📎 %s (%s)", offer.Name, humanSize(offer.Size))
			if tracked {
				ev.FilePath, _ = saved.(string)
			} else if dir, derr := downloadsDir(); derr == nil {
				ev.FilePath = filepath.Join(dir, safeFileName(offer.Name, offer.ID))
			}
		}
	case xfer.Outgoing:
		ev.Dir = "out"
		ev.To = peer.Hex()
		if status, limit := fileRefusalStatus(err); status != "" {
			ev.FileStatus, ev.FileLimit = status, limit
			ev.Text = fmt.Sprintf("📎 %s — %s", offer.Name, fileRefusalText(err))
		} else if err != nil {
			ev.FileStatus = "failed"
			ev.Text = fmt.Sprintf("📎 %s — send failed: %v", offer.Name, err)
		} else {
			ev.FileStatus = "sent"
			ev.Text = fmt.Sprintf("📎 %s (%s)", offer.Name, humanSize(offer.Size))
			// Point at the sender's kept served copy (DM only) so the "out"
			// event carries a file_url and the sender's own thumbnail renders.
			if offer.Group == "" {
				if d, derr := downloadsDir(); derr == nil {
					ev.FilePath = filepath.Join(d, sentCopyName(offer))
				}
			}
		}
	}
	// A backfill response (a file we explicitly requested) patches the existing
	// referenced message rather than creating a new one — emit a file-ready
	// event carrying the file id + its now-servable URL. Everything else
	// surfaces as a normal file event.
	switch {
	case wasRequested && err == nil:
		fileURL := ""
		if ev.FilePath != "" {
			fileURL = "/files/" + filepath.Base(ev.FilePath)
		}
		if offer.Group == "" {
			refileOffered(peer, offer.ID, fileURL)
		}
		if hub != nil {
			if body, mErr := json.Marshal(map[string]any{
				"channel":  "file-ready",
				"file_id":  offer.ID,
				"file_url": fileURL,
			}); mErr == nil {
				hub.broadcast(string(body))
			}
		}
	case hub != nil:
		hub.publishEvent(ev)
	}

	// Persist normal DM file events so they survive a cache wipe and reappear on
	// a fresh browser via /history (group files live in the group bucket, and
	// requested backfill responses patch an existing message — both skipped).
	// Best-effort — a persistence failure never blocks delivery.
	if offer.Group == "" && !wasRequested {
		// ID is the transfer id, the one name both ends share, so a delete
		// for everyone reaches this record on either side.
		msg := history.Message{
			Peer:       peer.Hex(),
			Outgoing:   dir == xfer.Outgoing,
			Text:       ev.Text,
			Timestamp:  time.Now().UTC(),
			ID:         offer.ID,
			FileID:     offer.ID,
			FileName:   offer.Name,
			FileSize:   offer.Size,
			FileStatus: ev.FileStatus,
			FileLimit:  ev.FileLimit,
		}
		if dir == xfer.Incoming {
			msg.From = peer.Hex()
		}
		// Both directions now keep a served copy, so a set FilePath yields the
		// /files/ URL history uses to re-render the thumbnail on any device.
		if ev.FilePath != "" {
			msg.FileURL = "/files/" + filepath.Base(ev.FilePath)
		}
		persistMessage(msg)
	}

	// Host-OS notification for a newly received file when no capable UI is
	// attached. Skip failures and backfill re-sends (which just fill in bytes
	// for a message already shown). Group file *references* already notify via
	// the group poller, and their bytes arrive as requested backfills — so this
	// covers the DM-file-received case the poller can't see.
	if dir == xfer.Incoming && err == nil && !wasRequested {
		desc := notifPreview("📎 " + fileKindLabel(offer.Name, offer.MIME) + ": " + offer.Name)
		if offer.Group != "" {
			notifyOSInboundThread(offer.Group, offer.Group,
				"Group message", displayName(peer.Hex())+": "+desc)
		} else {
			notifyOSInboundThread(peer.Hex(), peer.Hex(), displayName(peer.Hex()), desc)
		}
	}

	if err != nil {
		appLog("skychat: file %s %s <-> %s: %v", dir, offer.Name, peer, err)
	} else {
		appLog("skychat: file %s %s <-> %s (%s)", dir, offer.Name, peer, humanSize(offer.Size))
	}
}

// fileXferServing reports whether a manager serves under a context that has
// not ended. The caller holds fileMgrMu.
func fileXferServing() bool {
	return fileMgr != nil && (fileMgrCtx == nil || fileMgrCtx.Err() == nil)
}

// startFileXfer builds the file-transfer manager and starts listeners on the
// file port over the enabled networks. A nil appCl (standalone/no-net) disables
// it. A manager whose context ended is replaced, as an in-process restart needs.
func startFileXfer(ctx context.Context) {
	if appCl == nil {
		return
	}
	fileMgrMu.Lock()
	defer fileMgrMu.Unlock()
	if fileXferServing() {
		return
	}
	mgr := xfer.NewManager(xfer.Config{
		LocalPK: appCl.Config().VisorPK,
		Dial:    fileDialFunc,
		Port:    skyenv.SkychatFilePort,
		Accept:  acceptInbound,
		OnDone:  onXferDone,
		MaxSize: fileSizeLimit,
	})
	fileMgr, fileMgrCtx = mgr, ctx

	var listeners []net.Listener
	for _, netType := range enabledFileNets() {
		l, err := appCl.Listen(netType, routing.Port(skyenv.SkychatFilePort))
		if err != nil {
			appLog("skychat: file listen on %s failed: %v", netType, err)
			continue
		}
		appLog("skychat: file transfer listening on %s port %d", netType, skyenv.SkychatFilePort)
		listeners = append(listeners, l)
	}
	if len(listeners) == 0 {
		appLog("skychat: file transfer has no listeners (no network enabled)")
		return
	}
	go mgr.Serve(ctx, listeners...)
}

// enabledFileNets returns the networks to listen on for file transfer, mirroring
// the chat listenLoop gating.
func enabledFileNets() []appnet.Type {
	var nets []appnet.Type
	if useSkynet {
		nets = append(nets, appnet.TypeSkynet)
	}
	if useDmsg {
		nets = append(nets, appnet.TypeDmsg)
	}
	return nets
}

// sendFileToPeer streams the file at path to peer (1:1). It runs the transfer to
// completion (blocking) and returns the transfer id and the receiver's verdict.
func sendFileToPeer(ctx context.Context, peer cipher.PubKey, path string) (string, error) {
	return sendFile(ctx, peer, "", path)
}

// sendFile streams path to peer; when group != "" the offer is stamped with the
// group id (used by the group path). Shared by 1:1 and group sends. Allocates a
// fresh transfer id, uses the file's base name for display, and keeps a served
// sender copy.
func sendFile(ctx context.Context, peer cipher.PubKey, group, path string) (string, error) {
	return sendFileID(ctx, peer, group, path, newEventID(), filepath.Base(path), true)
}

// sendFileID is sendFile with an explicit transfer id + display name and
// control over whether a served sender copy is kept. The re-send (backfill)
// path passes the ORIGINAL id + name — so the requester correlates the file to
// the referenced message and sees the real filename — and keepCopy=false (the
// file is already served locally; re-copying could truncate a same-path source).
func sendFileID(ctx context.Context, peer cipher.PubKey, group, path, id, name string, keepCopy bool) (string, error) {
	fileMgrMu.Lock()
	mgr := fileMgr
	fileMgrMu.Unlock()
	if mgr == nil {
		return "", fmt.Errorf("skychat: file transfer not enabled")
	}
	f, err := os.Open(path) //nolint:gosec // operator-supplied local path to send
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }() //nolint:errcheck
	fi, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", path, err)
	}
	if fi.IsDir() {
		return "", fmt.Errorf("%s is a directory", path)
	}
	if err := fileSendCheck(fi.Size()); err != nil {
		return "", err
	}
	if name == "" {
		name = filepath.Base(path)
	}
	offer := xfer.Offer{
		ID:    id,
		Name:  name,
		Size:  fi.Size(),
		MIME:  mime.TypeByExtension(filepath.Ext(name)),
		Group: group,
	}
	// Keep a served copy of DM sends so the sender's own view + /history can
	// render a thumbnail (best-effort; a failure just means no sender-side
	// URL). Done before SendFile so the copy exists when onXferDone fires.
	if keepCopy && group == "" {
		if cErr := saveSentCopy(path, offer); cErr != nil {
			appLog("skychat: sender copy of %q failed: %v", name, cErr)
		}
	}
	rc, err := mgr.SendFile(ctx, peer, offer, f)
	if err != nil {
		if errors.Is(err, xfer.ErrUnreachable) && group == "" && keepCopy && parkFileOffer(ctx, peer, offer) {
			return offer.ID, errFileParked
		}
		// The body and its digest went out in full and only the receiver's
		// verdict is missing: the file IS on the peer's disk, so reporting a
		// failure here would be wrong (it showed up as "File send failed:
		// xfer: read receipt: EOF" on a file that arrived fine). Count it as
		// sent and say so in the log.
		if xfer.IsNoReceipt(err) {
			appLog("skychat: %q delivered to %s but the receipt never came back: %v", name, peer, err)
			return offer.ID, nil
		}
		return offer.ID, err
	}
	if !rc.OK && rc.Err != xfer.HeldReason {
		refused := &xfer.RefusedError{Reason: rc.Err}
		if text := fileRefusalText(refused); text != "" {
			return offer.ID, &peerRefusalError{refused: refused, text: text}
		}
		return offer.ID, fmt.Errorf("peer rejected transfer: %s", rc.Err)
	}
	return offer.ID, nil
}

// isGroupMember reports whether pk is a current member of the active CXO group
// groupID. Used by the auto-accept policy: a file stamped with a group we're in,
// coming from a fellow member, is accepted without a prompt.
func isGroupMember(groupID string, pk cipher.PubKey) bool {
	if cxoGroupSess == nil || groupID == "" || groupID != cxoGroup {
		return false
	}
	return slices.Contains(cxoGroupSess.PeerPKs(), pk)
}

// isChannelGroup reports whether groupID is a broadcast channel.
//
// Asked of the visor, which owns the record; a failure answers false, which
// degrades to the ordinary group rule rather than refusing files outright —
// the conservative direction for a transient RPC hiccup on a normal group,
// and a channel's bytes still only ever arrive by request in practice
// because its sender publishes a reference and nothing else.
//
// The standalone --cxo-group path is not consulted: it builds its record
// with a hardcoded public mode and every member an admin (see cxo_tcp.go),
// so it cannot host a channel at all.
func isChannelGroup(groupID string) bool {
	if groupID == "" || !pairEnable || !pairRPCAlive() {
		return false
	}
	var kind group.Kind
	if err := pairRPCCall("GroupGet", func(c visorapi.API) error {
		info, err := c.GroupGet(groupID)
		kind = info.Kind
		return err
	}); err != nil {
		return false
	}
	return kind.Channel()
}

// sendFileToGroup fans the file at path out to every current member of the
// active CXO group over an encrypted file stream (members auto-accept). It
// returns the number of members the send was dispatched to; per-member results
// surface as individual "out" chatEvents via onXferDone. A member that's offline
// simply fails its leg — the others are unaffected.
func sendFileToGroup(ctx context.Context, path string) (int, error) {
	if cxoGroupSess == nil || cxoGroup == "" {
		return 0, fmt.Errorf("skychat: no active group")
	}
	peers := cxoGroupSess.PeerPKs()
	if len(peers) == 0 {
		return 0, fmt.Errorf("skychat: group %q has no other members online", cxoGroup)
	}
	// Seal once, fan the sealed bytes out to everyone: the members share
	// the group key, so one container serves them all — and a leg that
	// reaches the wrong PK carries nothing readable. The sealed copy is
	// kept under the file's id (the same place the backfill path looks),
	// so a later re-request ships identical bytes.
	fileID := newEventID()
	name := filepath.Base(path)
	if err := storeGroupAttachment(path, cxoGroup, fileID, name); err != nil {
		return 0, err
	}
	dir, err := downloadsDir()
	if err != nil {
		return 0, err
	}
	path = filepath.Join(dir, sentCopyName(xfer.Offer{ID: fileID, Name: name}))
	for _, pk := range peers {
		go func() {
			sctx, cancel := context.WithTimeout(ctx, sendTimeout)
			defer cancel()
			// The id + name are carried explicitly so every member's copy
			// shares one file id — which is what the key derivation binds
			// to, and what a later backfill request names.
			if _, err := sendFileID(sctx, pk, cxoGroup, path, fileID, name, false); err != nil {
				appLog("skychat: group file to %s failed: %v", pk, err)
			}
		}()
	}
	return len(peers), nil
}

// humanSize renders a byte count as a short human string.
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// sendTimeout is the OUTER bound on one outbound file transfer — a backstop, no
// longer the thing that detects a dead peer. That job belongs to xfer's idle
// window (xfer.IdleWindow): a transfer is abandoned after that long with NO
// progress, so an unreachable / half-open peer still fails the /send-file
// request quickly, while a large file that keeps moving is not cut off.
//
// The previous value (3 minutes for the whole exchange) was a size limit in
// disguise: a 35 MB clip over a skynet route needs sustained ~200 KB/s to fit,
// and when it didn't, the deadline landed mid-body — or, worse, on the final
// receipt read, reporting a fully delivered file as failed.
const sendTimeout = 2 * time.Hour

// maxUploadMemory is the in-memory portion of a multipart upload before spilling
// to a temp file.
const maxUploadMemory = 8 << 20 // 8 MiB

// sendFileHandler serves POST /send-file. It sends a file either 1:1 (form field
// "pk"=recipient hex) or to the active group (form field "group"=group id or
// "1"), or keeps it without sending it at all (form field "local"=1, for the
// notes thread — see the case below). The file bytes come from a multipart
// "file" upload (browser) or, when no upload is present, a local "path" on the
// host (CLI). Responds with JSON {"id":...} on a dispatched send.
func sendFileHandler(ctx context.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		// A file send holds the response open for the whole transfer (a large
		// file over the mesh can take much longer than the server's default
		// WriteTimeout), so clear the per-request write deadline the way the SSE
		// handler does — otherwise the transfer is torn down mid-flight and the
		// UI sees a spurious failure. Best-effort: a wrapped writer that doesn't
		// support it still works, just under the default deadline.
		if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil {
			appLog("skychat: send-file clear write deadline: %v", err)
		}
		// A multipart upload spills large bodies to temp files internally.
		if err := r.ParseMultipartForm(maxUploadMemory); err != nil && r.MultipartForm == nil { //nolint
			// Not multipart — fall back to plain form values (path-based send).
			if perr := r.ParseForm(); perr != nil { //nolint
				http.Error(w, "bad form: "+perr.Error(), http.StatusBadRequest)
				return
			}
		}

		pkHex := strings.TrimSpace(r.FormValue("pk"))       //nolint
		groupVal := strings.TrimSpace(r.FormValue("group")) //nolint
		localVal := strings.TrimSpace(r.FormValue("local")) //nolint

		// Resolve the source file: uploaded bytes take priority over a host path.
		path, cleanup, name, err := resolveUploadOrPath(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if cleanup != nil {
			defer cleanup()
		}
		_ = name // name is derived from path inside sendFile
		// An upload over this node's limit is refused before it is offered.
		// A note is kept, not sent, so no limit applies to it.
		if localVal == "" && fileSendErrorWrite(w, fileSendCheck(uploadSize(r))) {
			return
		}

		sctx, cancel := context.WithTimeout(ctx, sendTimeout)
		defer func() {
			// The group path returns immediately (fan-out goroutines own their own
			// ctx); the 1:1 path completes synchronously, so cancel after it.
			if pkHex != "" {
				cancel()
			}
		}()

		switch {
		case groupVal != "":
			// Visor-managed group (browser /group): publish a file reference on
			// the feed; members pull the bytes on demand via file-backfill. Falls
			// back to the standalone --cxo-group fan-out when pairing is off.
			if pairEnable && pairRPCAlive() {
				id, url, serr := sendFileToVisorGroup(ctx, groupVal, path, name)
				cancel()
				if fileSendErrorWrite(w, serr) {
					return
				}
				if serr != nil {
					http.Error(w, serr.Error(), http.StatusBadGateway)
					return
				}
				writeJSON(w, map[string]any{"id": id, "file_url": url, "group": groupVal})
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				releaseOwnFileEcho(id)
				return
			}
			n, gerr := sendFileToGroup(ctx, path)
			if fileSendErrorWrite(w, gerr) {
				cancel()
				return
			}
			if gerr != nil {
				cancel()
				http.Error(w, gerr.Error(), http.StatusServiceUnavailable)
				return
			}
			cancel()
			writeJSON(w, map[string]any{"dispatched": n, "group": cxoGroup})
		case pkHex != "":
			var pk cipher.PubKey
			if perr := pk.Set(pkHex); perr != nil {
				http.Error(w, "bad pk: "+perr.Error(), http.StatusBadRequest)
				return
			}
			id, serr := sendFileToPeer(sctx, pk, path)
			if errors.Is(serr, errFileParked) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusAccepted)
				resp := map[string]any{"id": id, "pk": pkHex, "parked": true}
				if url := sentCopyURL(id, path); url != "" {
					resp["file_url"] = url
				}
				_ = json.NewEncoder(w).Encode(resp) //nolint:errcheck
				return
			}
			if fileSendErrorWrite(w, serr) {
				return
			}
			if serr != nil {
				http.Error(w, serr.Error(), http.StatusBadGateway)
				return
			}
			resp := map[string]any{"id": id, "pk": pkHex}
			// Point the sender's own bubble at our kept copy, so it survives the
			// page (its blob: URL does not). Omitted when no copy was kept.
			if url := sentCopyURL(id, path); url != "" {
				resp["file_url"] = url
			}
			writeJSON(w, resp)
		case localVal != "":
			// Keep the bytes, send nothing. This is the notes thread ("Saved
			// Messages"), which is a conversation with no peer: there is
			// nobody to offer the file to, and asking this handler to send it
			// anyway is what used to answer "bad pk: Invalid public key" — the
			// UI had no destination to put in the pk field, so it put the
			// thread's own name there.
			//
			// The copy is kept exactly the way a DM send keeps one, under the
			// same name and served from the same /files/ URL, so everything
			// downstream — the player, the waveform decode, /thumb, download —
			// treats a note's attachment as it treats any other kept file.
			// That is also what makes it survive a reload: the browser renders
			// its own attachment from a blob: URL, which dies with the page.
			//
			// Deliberately independent of the transfer manager: keeping a file
			// for yourself has no reason to require that file transfer is
			// enabled at all.
			cancel()
			id := newEventID()
			if cerr := saveSentCopy(path, xfer.Offer{ID: id, Name: filepath.Base(path)}); cerr != nil {
				http.Error(w, "keep file: "+cerr.Error(), http.StatusInternalServerError)
				return
			}
			resp := map[string]any{"id": id, "local": true}
			url := sentCopyURL(id, path)
			if url != "" {
				resp["file_url"] = url
			}
			if historyStore != nil {
				note := history.Message{ID: id, FileID: id, FileName: filepath.Base(path), FileStatus: "sent", FileURL: url}
				if fi, serr := os.Stat(path); serr == nil {
					note.FileSize = fi.Size()
				}
				if nerr := noteStore(pagePK(), note); nerr != nil {
					http.Error(w, "keep file: "+nerr.Error(), http.StatusInternalServerError)
					return
				}
			}
			writeJSON(w, resp)
		default:
			http.Error(w, "specify pk (1:1), group, or local", http.StatusBadRequest)
		}
	}
}

// resolveUploadOrPath returns a local filesystem path to send. If the request
// carries a multipart "file", it's saved to a temp file (returned with a cleanup
// func). Otherwise the "path" form value is used directly (no cleanup).
func resolveUploadOrPath(r *http.Request) (path string, cleanup func(), name string, err error) {
	if r.MultipartForm != nil {
		if f, hdr, ferr := r.FormFile("file"); ferr == nil {
			defer func() { _ = f.Close() }() //nolint:errcheck
			// A directory of its own keeps the original name for the offer without
			// touching a file of that name in the shared temp directory.
			dir, terr := os.MkdirTemp("", "skychat-upload-*")
			if terr != nil {
				return "", nil, "", fmt.Errorf("temp directory: %w", terr)
			}
			remove := func() { _ = os.RemoveAll(dir) } //nolint:errcheck
			tmpPath := filepath.Join(dir, safeFileName(hdr.Filename, "upload"))
			if cerr := uploadSave(tmpPath, f); cerr != nil {
				remove()
				return "", nil, "", fmt.Errorf("save upload: %w", cerr)
			}
			return tmpPath, remove, hdr.Filename, nil
		}
	}
	p := strings.TrimSpace(r.FormValue("path"))
	if p == "" {
		return "", nil, "", fmt.Errorf("no file: attach a multipart 'file' or set 'path'")
	}
	return p, nil, filepath.Base(p), nil
}

func uploadSave(path string, src io.Reader) error {
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // in a fresh temp directory
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close() //nolint:errcheck
		return err
	}
	return dst.Close()
}

// mediaContentType maps a media file extension to its MIME type, or "" for
// anything not a recognized audio/video type. Used to set an explicit
// Content-Type before serving so the UI's <video>/<audio> elements play
// reliably — http.ServeFile otherwise depends on the host's mime.types,
// which is inconsistent across OSes and often missing webm/ogg/m4a/etc.
func mediaContentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".ogv":
		return "video/ogg"
	case ".mov":
		return "video/quicktime"
	case ".mkv":
		return "video/x-matroska"
	case ".mp3":
		return "audio/mpeg"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".opus":
		return "audio/opus"
	case ".wav":
		return "audio/wav"
	case ".m4a", ".aac":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	case ".weba":
		return "audio/webm"
	}
	return ""
}

// downloadFileHandler serves GET /files/<name> from the downloads dir so a UI can
// fetch a received file. The name is sanitized to a base name rooted in the
// downloads dir (no traversal).
//
// Three shapes of file arrive here and each takes its own branch: a group
// attachment stored sealed (decrypted through a seekable reader), an ordinary
// plaintext file (served straight off disk), and a sealed one this visor holds
// no key for (refused, never served as bytes). Both serving branches honor HTTP
// Range, so <video>/<audio> streaming and seeking work either way.
func downloadFileHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	httputil.PeerContentHeaders(w.Header())
	name := strings.TrimPrefix(r.URL.Path, "/files/")
	name = safeFileName(name, "")
	if name == "" {
		http.Error(w, "no file", http.StatusBadRequest)
		return
	}
	dir, err := downloadsDir()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Set an explicit media Content-Type when we recognize the extension;
	// http.ServeFile keeps a Content-Type already on the header rather than
	// re-sniffing, so this wins for audio/video the host's mime table misses.
	if ct := mediaContentType(name); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if fileOpensAsDocument(name) {
		w.Header().Set("Content-Disposition", "attachment")
	}
	// name is a sanitized base name (safeFileName strips separators + traversal),
	// so the join stays rooted in the downloads dir.
	full := filepath.Join(dir, name) //nolint:gosec // name sanitized by safeFileName

	// A group attachment is stored sealed (filecrypt.go). Serve the
	// decrypted view: ServeContent over the seekable reader keeps Range
	// requests working, so <video> seeking behaves exactly as it did when
	// the bytes on disk were the file.
	rs, err := openAttachment(full)
	switch {
	case err == nil:
		defer func() { _ = rs.Close() }() //nolint:errcheck
		modTime := time.Time{}
		if fi, sErr := os.Stat(full); sErr == nil { //nolint:gosec // full = downloadsDir + safeFileName'd base name
			modTime = fi.ModTime()
		}
		// Prefer the name the sender stored inside the container for the
		// content-type sniff: the served copy on disk is id-named, so its
		// extension is the right one, but a received copy may not be.
		sniffName := name
		if hdr := rs.Header(); hdr.Name != "" {
			sniffName = hdr.Name
		}
		if ct := mediaContentType(sniffName); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		http.ServeContent(w, r, sniffName, modTime, rs)
		return
	case errors.Is(err, errNotSealed):
		// Ordinary file — a DM attachment, a public-group one, or one from
		// before sealing existed.
		http.ServeFile(w, r, full) //nolint:gosec
		return
	case errors.Is(err, fs.ErrNotExist):
		http.NotFound(w, r)
		return
	default:
		// Sealed, but no key we hold opens it: a group we have left, or an
		// epoch we never received. Say so rather than serving ciphertext
		// that would render as a corrupt image.
		appLog("skychat: serving %q: %v", name, err)
		http.Error(w, "attachment is encrypted for a group key this visor does not hold", http.StatusForbidden)
		return
	}
}

// fileOpensAsDocument reports whether a browser would open the file as a page
// of its own, which the sandbox then breaks, so it is downloaded.
func fileOpensAsDocument(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".htm", ".html", ".xhtml", ".shtml", ".svg", ".xml", ".pdf":
		return true
	}
	return false
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v) //nolint:errcheck
}

// thumbMaxDim bounds the longest side of a generated thumbnail. 640px is
// crisp for an in-chat preview on hi-dpi displays while keeping the JPEG
// small (tens of KB) — so the browser fetches a lightweight thumbnail
// instead of decoding the full-resolution original for every preview.
const thumbMaxDim = 640

// makeThumbnail decodes the image at srcPath and returns a copy scaled to
// fit within maxDim×maxDim (aspect preserved). Returns an error for a
// missing file or an undecodable/non-image payload — the caller surfaces
// that so the UI can fall back to the full file.
func makeThumbnail(srcPath string, maxDim int) (image.Image, error) { //nolint:unparam
	// A sealed group attachment is decoded through its decrypting reader;
	// anything else is opened from disk as before. A sealed file we cannot
	// open surfaces as an error, which the handler turns into the same 415
	// the UI already knows how to fall back from.
	if rs, err := openAttachment(srcPath); err == nil {
		defer func() { _ = rs.Close() }() //nolint:errcheck
		return thumbnailDecode(rs, maxDim, true)
	} else if !errors.Is(err, errNotSealed) {
		return nil, err
	}
	f, err := os.Open(srcPath) //nolint:gosec // rooted in the downloads dir by the handler
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() //nolint:errcheck
	return thumbnailDecode(f, maxDim, false)
}

// thumbnailMaxPixels bounds a decode. A small file can claim any dimensions,
// and four bytes a pixel would take the visor's memory.
const thumbnailMaxPixels = 100_000_000

func thumbnailDecode(rs io.ReadSeeker, maxDim int, orient bool) (image.Image, error) {
	cfg, _, err := image.DecodeConfig(rs)
	if err != nil {
		return nil, err
	}
	if int64(cfg.Width)*int64(cfg.Height) > thumbnailMaxPixels {
		return nil, fmt.Errorf("image of %dx%d pixels is too large", cfg.Width, cfg.Height)
	}
	if _, err := rs.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	img, err := imaging.Decode(rs, imaging.AutoOrientation(orient))
	if err != nil {
		return nil, err
	}
	return imaging.Fit(img, maxDim, maxDim, imaging.Lanczos), nil
}

// thumbnailHandler serves GET /thumb/<name>: a downscaled JPEG of a received
// image from the downloads dir. On any decode failure (a non-image file, or
// a format the decoder can't handle) it returns 415 so the UI's <img>
// onerror falls back to the full file at /files/<name>. The name is
// sanitized to a base name rooted in the downloads dir (no traversal), the
// same guard downloadFileHandler uses.
func thumbnailHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	name := safeFileName(strings.TrimPrefix(r.URL.Path, "/thumb/"), "")
	if name == "" {
		http.Error(w, "no file", http.StatusBadRequest)
		return
	}
	dir, err := downloadsDir()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// name is a sanitized base name, so the join stays inside downloadsDir.
	thumb, err := makeThumbnail(filepath.Join(dir, name), thumbMaxDim)
	if err != nil {
		http.Error(w, "not a decodable image", http.StatusUnsupportedMediaType)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	if err := imaging.Encode(w, thumb, imaging.JPEG); err != nil {
		// Headers/body may be partially written by now; a log line is all
		// we can do (the client will see a truncated image and can retry).
		appLog("skychat: thumbnail encode %q: %v", name, err)
	}
}
