// Package call pkg/skychat/call/resume.go c3-app-chat
package call

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// ResumeBudget is how long a call tries to rebuild its media conn before hanging up. 30s
// covers a dmsg reconnect and a Wi-Fi to cellular handover.
const ResumeBudget = 30 * time.Second

// resumeRetryInterval paces re-dials, since the first usually fails while the new transport
// is still being dialed.
const resumeRetryInterval = 2 * time.Second

// resumeAttemptBudget caps one re-dial, since an unroutable dial is slow and would use the
// whole budget.
const resumeAttemptBudget = 8 * time.Second

// adoptWaitBudget is how long the answering side waits for a re-dial. It exceeds
// ResumeBudget because the two sides notice a dead conn up to a minute apart.
const adoptWaitBudget = ResumeBudget + 30*time.Second

// ErrResumeRefused means the peer said no, so it is final. Only transport failures are
// worth retrying.
var ErrResumeRefused = errors.New("voice: resume refused")

// resumeOutbound re-dials from the caller's side until the budget runs out. Only the caller
// dials, so one call never gets two conns.
func (m *Manager) resumeOutbound(ctx context.Context, callID string, peer cipher.PubKey) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, ResumeBudget)
	defer cancel()

	ticker := time.NewTicker(resumeRetryInterval)
	defer ticker.Stop()
	var lastErr error
	for {
		attemptCtx, attemptCancel := context.WithTimeout(ctx, resumeAttemptBudget)
		conn, err := m.sig.Resume(attemptCtx, peer, callID)
		attemptCancel()
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if errors.Is(err, ErrResumeRefused) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			// Return the last attempt's error, which says why, not the context's deadline error.
			return nil, fmt.Errorf("voice: gave up reconnecting after %s: %w", ResumeBudget, lastErr)
		case <-ticker.C:
		}
	}
}

// handleResume hands a re-dialed conn to its call or declines. It searches live calls,
// since this side may not have noticed the break.
func (m *Manager) handleResume(sig Sig, conn net.Conn) {
	m.mu.Lock()
	sess := m.calls[sig.CallID]
	m.mu.Unlock()
	if sess == nil {
		// No live call of that id. Nothing to attach to, and nothing worth
		// telling the dialer beyond that.
		_ = writeSig(conn, Sig{Type: SigDecline, CallID: sig.CallID, FromPK: m.cfg.LocalPK, Reason: "no such call"}) //nolint:errcheck
		_ = conn.Close()                                                                                             //nolint:errcheck
		return
	}
	if !m.isFromPeer(sess.Peer(), sig, conn) {
		_ = writeSig(conn, Sig{Type: SigDecline, CallID: sig.CallID, FromPK: m.cfg.LocalPK, Reason: "resume from the wrong peer"}) //nolint:errcheck
		_ = conn.Close()                                                                                                           //nolint:errcheck
		m.log.WithField("call", sig.CallID).Warn("voice: refused a resume that did not come from the call's peer")
		return
	}
	if sess.Closed() {
		// Hung up but not yet dropped, so decline, or the dialer sees a failure and restarts its
		// budget.
		_ = writeSig(conn, Sig{Type: SigDecline, CallID: sig.CallID, FromPK: m.cfg.LocalPK, Reason: "call ended"}) //nolint:errcheck
		_ = conn.Close()                                                                                           //nolint:errcheck
		return
	}
	// Accept before adopting, so the session owns the conn when the dialer's media arrives.
	ack := Sig{Type: SigAccept, CallID: sig.CallID, FromPK: m.cfg.LocalPK, Codec: m.cfg.Codec.Name(), MediaPort: m.cfg.SignalPort, Resume: true}
	if err := writeSig(conn, ack); err != nil {
		_ = conn.Close() //nolint:errcheck
		return
	}
	if !sess.AdoptConn(conn) {
		_ = conn.Close() //nolint:errcheck // hung up in the meantime
	}
}

// peerNamed is a conn whose transport handshake names the peer. It is optional because
// routed skynet conns cannot.
type peerNamed interface {
	RemotePK() cipher.PubKey
}

// isFromPeer checks that an invite, a resume or a tone request comes from peer.
// The connection's own key decides, and the claimed FromPK only without one.
func (m *Manager) isFromPeer(peer cipher.PubKey, sig Sig, conn net.Conn) bool {
	if pn, ok := conn.(peerNamed); ok {
		return pn.RemotePK() == peer
	}
	if m.cfg.ConnPeer != nil {
		if pk, ok := m.cfg.ConnPeer(conn); ok {
			return pk == peer
		}
	}
	return sig.FromPK == peer
}
