// Package cliskychat cmd/skywire-cli/commands/skychat/tui_unified_io.go c4-vis-cli
//
// IO helpers for the unified TUI over the chat-app's /history/peers and the group RPCs.
// Group polling reconnects quietly, so a visor restart does not spam the history.

package cliskychat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// fetchHistoryPeers returns the PKs with any 1:1 history. It returns an empty list and
// no error when persistence is disabled.
func fetchHistoryPeers(addr string) ([]string, error) {
	url := fmt.Sprintf("http://%s/history/peers", addr)
	hc := &http.Client{Transport: chatTransport, Timeout: 5 * time.Second}
	resp, err := hc.Get(url) //nolint:gosec
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode == http.StatusServiceUnavailable {
		// Persistence off — no peers known via this path. Not a
		// hard error; just an empty list.
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body) //nolint:errcheck
		return nil, fmt.Errorf("history/peers %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var peers []string
	if err := json.NewDecoder(resp.Body).Decode(&peers); err != nil {
		return nil, err
	}
	// Drop self-PK if it sneaks in.
	myPK := localVisorPKFromStatus(addr)
	out := peers[:0]
	for _, p := range peers {
		if p != myPK {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out, nil
}

// localVisorPKFromStatus reads the local visor PK from /status, or "" on failure.
// It is only a sanity filter.
func localVisorPKFromStatus(addr string) string {
	url := fmt.Sprintf("http://%s/status", addr)
	hc := &http.Client{Transport: chatTransport, Timeout: 1 * time.Second}
	resp, err := hc.Get(url) //nolint:gosec
	if err != nil {
		return ""
	}
	defer resp.Body.Close() //nolint:errcheck
	var s struct {
		VisorPK string `json:"visor_pk"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return ""
	}
	return s.VisorPK
}

// fetchGroupList returns the known groups, or an empty slice if grouping is disabled or
// the RPC dial fails, so the picker still renders DMs.
func fetchGroupList() ([]visorapi.GroupInfo, error) {
	c, err := clirpc.ClientQuiet(nil)
	if err != nil {
		return nil, err
	}
	return c.GroupList()
}

// loadPickerInline is the synchronous loadPicker, for an immediate refresh after a join
// or create. It returns the entries, the DM error and the group error.
func loadPickerInline() ([]pickerEntry, string, string) {
	var entries []pickerEntry
	dmErr := ""
	groupErr := ""

	peers, err := fetchHistoryPeers(defaultAddrForRefresh())
	if err != nil {
		dmErr = err.Error()
	}
	for _, p := range peers {
		e := pickerEntry{kind: "dm", id: p, display: p}
		if alias := lookupAlias(p); alias != "" {
			e.display = alias
		}
		entries = append(entries, e)
	}

	groups, gErr := fetchGroupList()
	if gErr != nil {
		groupErr = gErr.Error()
	}
	for _, g := range groups {
		entries = append(entries, pickerEntry{
			kind:    "group",
			id:      g.ID,
			display: g.Name,
			subline: fmt.Sprintf("%d members · %s", len(g.Members), g.Role),
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].kind != entries[j].kind {
			return entries[i].kind == "dm"
		}
		return entries[i].display < entries[j].display
	})

	return entries, dmErr, groupErr
}

// defaultAddrForRefresh returns the package-level httpAddr, since tea.Msg producers
// cannot reach the model's addr field.
func defaultAddrForRefresh() string {
	return httpAddr
}

// groupSendRPC publishes a group message over the visor RPC and returns the error so the
// TUI can show it.
func groupSendRPC(groupID, text string) error {
	if strings.TrimSpace(groupID) == "" {
		return errors.New("group id required")
	}
	c, err := clirpc.ClientQuiet(nil)
	if err != nil {
		return err
	}
	return c.GroupSend(visorapi.GroupSendArgs{ID: groupID, Text: text})
}

// groupJoinRPC joins a group from an invite token, with or without the "skychat:invite:"
// prefix.
func groupJoinRPC(invite string) error {
	invite = strings.TrimSpace(invite)
	invite = strings.TrimPrefix(invite, "skychat:invite:")
	if invite == "" {
		return errors.New("empty invite")
	}
	c, err := clirpc.ClientQuiet(nil)
	if err != nil {
		return err
	}
	_, err = c.GroupJoin(visorapi.GroupJoinArgs{Invite: "skychat:invite:" + invite})
	return err
}

// groupCreateRPC creates a public group owned by the local visor. The caller refreshes
// the picker.
func groupCreateRPC(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("group name required")
	}
	c, err := clirpc.ClientQuiet(nil)
	if err != nil {
		return err
	}
	_, _, err = c.GroupCreate(visorapi.GroupCreateArgs{
		Name: name,
		Mode: skychatgroup.ModePublic,
	})
	return err
}

// runGroupPollLoop pumps group messages onto inCh until ctx is canceled, reconnecting
// with backoff capped at 30s. Errors go only to errCh.
func runGroupPollLoop(ctx context.Context, inCh chan<- groupTUIMsg, errCh chan<- error) {
	const (
		pollInterval = 1 * time.Second
		minBackoff   = 1 * time.Second
		maxBackoff   = 30 * time.Second
	)
	defer close(inCh)

	var since time.Time
	rpc, err := clirpc.ClientQuiet(nil)
	if err != nil {
		select {
		case errCh <- err:
		case <-ctx.Done():
			return
		}
		// Try to recover by reconnect loop below.
	}
	backoff := minBackoff
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if rpc == nil {
			if newCl, cErr := clirpc.ClientQuiet(nil); cErr == nil {
				rpc = newCl
				backoff = minBackoff
			} else {
				select {
				case <-ctx.Done():
					return
				case <-time.After(backoff):
				}
				if backoff < maxBackoff {
					backoff *= 2
					if backoff > maxBackoff {
						backoff = maxBackoff
					}
				}
				continue
			}
		}
		msgs, err := rpc.GroupPoll(since)
		if err != nil {
			rpc = nil
			select {
			case errCh <- err:
			default:
			}
			continue
		}
		for _, msg := range msgs {
			if msg.Arrived.After(since) {
				since = msg.Arrived
			}
			select {
			case <-ctx.Done():
				return
			case inCh <- groupTUIMsg{
				GroupID:  msg.GroupID,
				SenderPK: msg.SenderPK.Hex(),
				Body:     msg.Text,
				When:     msg.TS,
			}:
			}
		}
	}
}
