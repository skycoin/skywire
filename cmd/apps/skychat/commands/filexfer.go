// Package commands cmd/apps/skychat/commands/filexfer.go c4-app-chat
//
// File sharing over pkg/skychat/xfer on its own stream, so large files never block chat.
// Files from established peers and group members are auto-accepted.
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

// isEstablishedPeer reports whether a live conn to pk exists, for the auto-accept policy. Group
// membership is handled in filexfer_group.go.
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

// fileDialFunc opens a transfer stream to peer on SkychatFilePort, skynet first then dmsg,
// like the chat conn.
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
	// A channel accepts only files we requested, even from an admin, because its audience is
	// unbounded. Blocked peers are refused, and unaccepted peers' 1:1 files are declined.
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
	// A requested file is accepted from any peer, and this is the only way channel files arrive.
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

// holdInbound shows and stores a file offered but not taken, in the conversation or in the
// sender's request while they wait to be accepted.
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

// safeFileName reduces an offered name to a safe base name, or the transfer id. It strips both
// separators on every OS to block traversal from a peer on another OS.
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

// sentCopyName is <transfer id><ext> for the sender's kept copy, so it never clobbers another
// file. safeFileName leaves it unchanged, so /files/ and /thumb/ resolve it.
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

// saveSentCopy keeps a served copy of an outbound DM file so the sender's UI and /history can
// show it. The caller skips groups.
func saveSentCopy(srcPath string, offer xfer.Offer) error {
	dir, err := downloadsDir()
	if err != nil {
		return err
	}
	return copyFile(srcPath, filepath.Join(dir, sentCopyName(offer)))
}

// sentCopyURL is the /files/ URL of the kept DM copy, or "" if none, so media survives a
// reload. srcPath decides the extension, as in the offer and sentCopyName.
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
	// A requested backfill emits file-ready to patch the existing message instead of adding one.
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
	case wasRequested:
		// The message that offers the file stays, and it can be asked for again.
	case hub != nil:
		hub.publishEvent(ev)
	}

	// Persist DM file events so /history survives a cache wipe. Group files and backfill responses
	// are handled elsewhere.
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

	// Notify for a new DM file. Group file references already notify through the group poller, and
	// their bytes arrive as backfills.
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

// startFileXfer builds the transfer manager and listeners on the file port. A nil appCl
// disables it, and a manager whose context ended is replaced for in-process restarts.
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

// sendFile streams path to peer under a fresh transfer id and keeps a served sender copy. A
// non-empty group stamps the offer with that group id.
func sendFile(ctx context.Context, peer cipher.PubKey, group, path string) (string, error) {
	return sendFileID(ctx, peer, group, path, newEventID(), filepath.Base(path), true)
}

// sendFileID is sendFile with a given id and name, used by backfill with keepCopy false, since
// re-copying could truncate the source when it is the served copy.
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
	// Copy before SendFile so it exists when onXferDone fires. A failure only loses the URL.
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
		// Only the receiver's verdict is missing and the file is on the peer's disk, so count it sent.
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

// isGroupMember reports whether pk is a current member of CXO group groupID, so auto-accept can
// take group files from fellow members.
func isGroupMember(groupID string, pk cipher.PubKey) bool {
	if cxoGroupSess == nil || groupID == "" || groupID != cxoGroup {
		return false
	}
	return slices.Contains(cxoGroupSess.PeerPKs(), pk)
}

// isChannelGroup asks the visor whether groupID is a broadcast channel. A failure answers
// false, so a transient RPC error does not refuse a normal group's files.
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

// sendFileToGroup sends path to every member of the active CXO group and returns how many were
// dispatched. Results arrive through onXferDone, and an offline member fails only its own leg.
func sendFileToGroup(ctx context.Context, path string) (int, error) {
	if cxoGroupSess == nil || cxoGroup == "" {
		return 0, fmt.Errorf("skychat: no active group")
	}
	peers := cxoGroupSess.PeerPKs()
	if len(peers) == 0 {
		return 0, fmt.Errorf("skychat: group %q has no other members online", cxoGroup)
	}
	// Seal once for all members and keep the sealed copy under the file id, so a later re-request
	// ships identical bytes.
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
			// Pass id and name explicitly so all copies share the file id that the key derivation binds to.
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

// sendTimeout is only a backstop for one outbound file. xfer.IdleWindow detects dead peers, so
// this stays long enough not to cut off large files that keep moving.
const sendTimeout = 2 * time.Hour

// maxUploadMemory is the in-memory portion of a multipart upload before spilling
// to a temp file.
const maxUploadMemory = 8 << 20 // 8 MiB

// sendFileHandler serves POST /send-file to "pk", to "group", or keeps it unsent ("local"=1).
// Bytes come from a "file" upload or a host "path".
func sendFileHandler(ctx context.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		// The response stays open for the whole transfer, so clear the server's write deadline.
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
			// A visor-managed group publishes a reference and members pull bytes by backfill. With pairing
			// off, fall back to the --cxo-group fan-out.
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
			// The notes thread has no peer, so keep the file as a DM copy is kept and send nothing. This
			// must work even when file transfer is disabled.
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

// resolveUploadOrPath returns a local path to send, either a temp file saved from a multipart
// "file" (with cleanup) or the "path" form value.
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

// mediaContentType returns the MIME type of an audio or video extension, or "". It is set
// explicitly because the host's mime.types is inconsistent across OSes.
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

// downloadFileHandler serves GET /files/<name> from the downloads dir with Range support. It
// decrypts sealed files and refuses those with no key.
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
	// http.ServeFile keeps a preset Content-Type, so this wins where the host's mime table misses.
	if ct := mediaContentType(name); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if fileOpensAsDocument(name) {
		w.Header().Set("Content-Disposition", "attachment")
	}
	// name is a sanitized base name (safeFileName strips separators + traversal),
	// so the join stays rooted in the downloads dir.
	full := filepath.Join(dir, name) //nolint:gosec // name sanitized by safeFileName

	// A group attachment is stored sealed. ServeContent over the seekable reader keeps Range.
	rs, err := openAttachment(full)
	switch {
	case err == nil:
		defer func() { _ = rs.Close() }() //nolint:errcheck
		modTime := time.Time{}
		if fi, sErr := os.Stat(full); sErr == nil { //nolint:gosec // full = downloadsDir + safeFileName'd base name
			modTime = fi.ModTime()
		}
		// Sniff the type from the name stored in the container, as a received copy's name may differ.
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
		// No key opens it, so report that instead of serving ciphertext as a corrupt image.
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

// thumbMaxDim is the longest side of a thumbnail, crisp on hi-dpi while the JPEG stays tens
// of KB.
const thumbMaxDim = 640

// makeThumbnail returns the image at srcPath scaled to fit maxDim. It errors on a missing or
// non-image file so the UI can fall back to the full file.
func makeThumbnail(srcPath string, maxDim int) (image.Image, error) { //nolint:unparam
	// Decode a sealed file through its reader. One we cannot open errors and becomes a 415.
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

// thumbnailHandler serves GET /thumb/<name> as a JPEG. A decode failure returns 415 so <img>
// falls back to /files/, and the name is rooted in the downloads dir.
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
