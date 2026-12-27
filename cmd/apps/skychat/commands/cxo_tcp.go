// Package commands cmd/apps/skychat/commands/cxo_tcp.go c4-app-chat
//
// CXO messaging over native TCP without dmsg, opt-in via --cxo and usable in --standalone.
// See docs/skychat_cxo_tcp_standalone.md.
package commands

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skychat/group"
)

// cxoGroupNominalPort is a non-zero placeholder for group.Record.Port, which TCP mode does not
// use. The session's real listener is --cxo-listen.
const cxoGroupNominalPort uint16 = 8870

var (
	cxoEnable bool
	cxoListen string
	cxoPeers  []string

	cxoGroup      string // --cxo-group <id>: enable federated group mode
	cxoGroupOwner string // --cxo-group-owner <pk>
	cxoGroupName  string // --cxo-group-name: shown in the web page

	cxoMu           sync.Mutex
	cxoPub          *treestore.Publisher
	cxoMyPK         cipher.PubKey
	cxoSubs         []*treestore.Subscriber
	cxoSeq          atomic.Uint64
	cxoGroupSess    *group.Session
	cxoGroupOwnerPK cipher.PubKey
	cxoGroupMembers []cipher.PubKey
	cxoGroupRole    group.Role
)

// startCXOTCP publishes our feed on --cxo-listen and follows every --cxo-peer feed when --cxo
// is set. The feed PK equals the chat identity, resolved as for tcp-direct.
func startCXOTCP(ctx context.Context) error {
	// --cxo-group replaces the flat per-feed mesh with the group subsystem over the same transport.
	if cxoGroup != "" {
		return startCXOGroup(ctx)
	}
	if !cxoEnable {
		return nil
	}
	pk, sk, source, err := resolveTCPIdentity()
	if err != nil {
		return fmt.Errorf("cxo: %w", err)
	}
	pub, err := treestore.NewWithTCP(cxoListen, sk, treestore.PubConfig{
		InMemoryDB:  true,
		BatchWindow: 300 * time.Millisecond,
	})
	if err != nil {
		return fmt.Errorf("cxo: publisher on %s: %w", cxoListen, err)
	}
	cxoMu.Lock()
	cxoPub = pub
	cxoMyPK = pk
	cxoMu.Unlock()
	appLog("skychat: cxo feed publishing as pk=%s on %s (identity source: %s)", pk, cxoListen, source)

	for _, spec := range cxoPeers {
		feedPK, addr, perr := parseCXOPeer(spec)
		if perr != nil {
			appLog("skychat: cxo skipping invalid --cxo-peer %q: %v", spec, perr)
			continue
		}
		sub, serr := treestore.NewSubscriberTCP("", feedPK, treestore.SubConfig{InMemoryDB: true})
		if serr != nil {
			appLog("skychat: cxo subscriber for %s failed: %v", feedPK, serr)
			continue
		}
		fpk := feedPK.Hex()
		sub.OnUpdate(func(events []treestore.UpdateEvent) {
			for _, ev := range events {
				if ev.Value == nil {
					continue
				}
				surfaceCXOInbound(fpk, string(ev.Value))
			}
		})
		cxoMu.Lock()
		cxoSubs = append(cxoSubs, sub)
		cxoMu.Unlock()
		// Retry the first dial because the peer may not be listening yet. ConnectTCP arms its
		// reconnect watchdog only after a first success.
		go cxoDialUntilConnected(ctx, sub, addr, fpk)
	}

	go func() {
		<-ctx.Done()
		cxoMu.Lock()
		defer cxoMu.Unlock()
		for _, s := range cxoSubs {
			_ = s.Close() //nolint:errcheck
		}
		if cxoPub != nil {
			_ = cxoPub.Close() //nolint:errcheck
		}
	}()
	return nil
}

// cxoDialUntilConnected retries Subscriber.ConnectTCP with capped backoff until the first
// success, after which the subscriber's reconnect watchdog takes over.
func cxoDialUntilConnected(ctx context.Context, sub *treestore.Subscriber, addr, fpk string) {
	backoff := time.Second
	for {
		err := sub.ConnectTCP(ctx, addr)
		if err == nil {
			appLog("skychat: cxo subscribed to feed %s via %s", fpk, addr)
			return
		}
		appLog("skychat: cxo dial %s (%s) failed, retry in %s: %v", addr, fpk, backoff, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// publishCXO publishes a chat message body to our own CXO feed. Every
// peer subscribed to our feed receives it. Returns the leaf path used.
func publishCXO(body string) (string, error) {
	cxoMu.Lock()
	sess := cxoGroupSess
	pub := cxoPub
	cxoMu.Unlock()
	// Federated group mode: outbound goes through the group session
	// (publishes to our own member feed; the group receives via subs).
	if sess != nil {
		return "group", sess.Send(body)
	}
	if pub == nil {
		return "", fmt.Errorf("cxo publisher not ready")
	}
	seq := cxoSeq.Add(1)
	// Timestamp-nano + seq keeps paths lexically ordered and unique even
	// for two messages within the same nanosecond.
	path := fmt.Sprintf("msgs/%019d-%06d", time.Now().UTC().UnixNano(), seq)
	if err := pub.Put(path, []byte(body)); err != nil {
		return "", err
	}
	return path, nil
}

// startCXOGroup opens a CXO group over native TCP (--cxo-group, --cxo-group-owner, members
// from --cxo-peer tcp://<pk>@host:port). Every member is an admin so all follow each other.
func startCXOGroup(ctx context.Context) error {
	pk, sk, source, err := resolveTCPIdentity()
	if err != nil {
		return fmt.Errorf("cxo-group: %w", err)
	}
	var ownerPK cipher.PubKey
	if err := ownerPK.Set(cxoGroupOwner); err != nil {
		return fmt.Errorf("cxo-group: invalid --cxo-group-owner %q: %w", cxoGroupOwner, err)
	}

	peerAddrs := make(map[cipher.PubKey]string)
	members := []cipher.PubKey{pk}
	for _, spec := range cxoPeers {
		ppk, addr, perr := parseCXOPeer(spec)
		if perr != nil {
			appLog("skychat: cxo-group skipping invalid --cxo-peer %q: %v", spec, perr)
			continue
		}
		peerAddrs[ppk] = addr
		members = append(members, ppk)
	}

	role := group.RoleMember
	if pk == ownerPK {
		role = group.RoleOwner
	}

	sess, err := group.Open(group.Config{
		MyPK: pk,
		MySK: sk,
		Record: group.Record{
			ID:      cxoGroup,
			OwnerPK: ownerPK,
			Port:    cxoGroupNominalPort,
			Mode:    group.ModePublic,
			Members: members,
			Admins:  members, // full-mesh: every member follows every other
			Role:    role,
		},
		TCPListenAddr: cxoListen,
		PeerAddrs:     peerAddrs,
		DataDir:       filepath.Join(os.TempDir(), "skychat-cxo-data"),
		Logger:        logging.MustGetLogger("skychat-cxo-group"),
		BatchWindow:   300 * time.Millisecond,
	})
	if err != nil {
		return fmt.Errorf("cxo-group: open %q: %w", cxoGroup, err)
	}
	cxoMu.Lock()
	cxoGroupSess = sess
	cxoMyPK = pk
	cxoGroupOwnerPK = ownerPK
	cxoGroupMembers = members
	cxoGroupRole = role
	cxoMu.Unlock()
	appLog("skychat: cxo-group %q OPEN as pk=%s role=%s on %s, %d members (identity source: %s)",
		cxoGroup, pk, role, cxoListen, len(members), source)

	sess.SetMessageHandler(func(_ string, sender cipher.PubKey, msg group.Message) {
		surfaceCXOGroupMessage(sender, msg, "in")
	})
	go func() {
		if cerr := sess.Connect(ctx); cerr != nil {
			appLog("skychat: cxo-group Connect: %v", cerr)
		}
	}()
	// group.Session does not retry a failed initial peer connect, so retry peers that never
	// delivered. The tick is short so members starting together do not wait long.
	go func() {
		t := time.NewTicker(3 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				for _, ppk := range members {
					if ppk == pk || !sess.PeerLastInbound(ppk).IsZero() {
						continue
					}
					rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
					if rerr := sess.ReconnectPeer(rctx, ppk); rerr != nil {
						appLog("skychat: cxo-group reconnect %s: %v", ppk, rerr)
					}
					cancel()
				}
			}
		}
	}()
	go func() {
		<-ctx.Done()
		_ = sess.Close() //nolint:errcheck
	}()
	return nil
}

// surfaceCXOInbound pushes a message received from a subscribed CXO feed
// onto the SSE hub, mirroring handleConn's inbound clientMsg shape.
func surfaceCXOInbound(senderPK, text string) {
	if chatCtrl != nil {
		chatCtrl.NoteInbound()
	}

	hub.publishEvent(chatEvent{
		ID:        newEventID(),
		Channel:   channelGroup,
		Transport: "cxo",
		Dir:       "in",
		From:      senderPK,
		GroupID:   cxoGroup,
		Text:      text,
	})
}

// parseCXOPeer parses "tcp://<feedpk>@<host:port>".
func parseCXOPeer(spec string) (cipher.PubKey, string, error) {
	s := strings.TrimPrefix(spec, "tcp://")
	at := strings.IndexByte(s, '@')
	if at <= 0 {
		return cipher.PubKey{}, "", fmt.Errorf("expected tcp://<feedpk>@<host:port>")
	}
	var pk cipher.PubKey
	if err := pk.Set(s[:at]); err != nil {
		return cipher.PubKey{}, "", fmt.Errorf("invalid feed pk: %w", err)
	}
	addr := s[at+1:]
	if addr == "" {
		return cipher.PubKey{}, "", fmt.Errorf("missing host:port")
	}
	return pk, addr, nil
}
