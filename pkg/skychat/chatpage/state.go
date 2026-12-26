// Package chatpage pkg/skychat/chatpage/state.go c4-app-chat
package chatpage

import (
	"encoding/base64"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// pageState is what the page keeps between requests: the peers' profiles,
// fetched over the network at most once per profileTTL, and the ids of the
// messages a read receipt was already sent for.
type pageState struct {
	mu       sync.Mutex
	profiles map[string]cachedProfile
	read     map[string]bool
	// fetching are the keys whose profile a background fetch is getting,
	// and fetchSlots bounds how many run at once.
	fetching   map[string]bool
	fetchSlots chan struct{}
}

type cachedProfile struct {
	p  visorapi.Profile
	ok bool
	at time.Time
}

// fresh is whether the cached answer is recent enough to keep. A failed
// fetch is retried sooner, so one timeout does not hide a name for long.
func (e cachedProfile) fresh() bool {
	if e.ok {
		return time.Since(e.at) < profileTTL
	}
	return time.Since(e.at) < profileRetry
}

const (
	profileTTL   = 30 * time.Minute
	profileRetry = 2 * time.Minute
	// readMax bounds the read receipt set, which restarts when full.
	readMax = 5000
	// readWindow is how old an inbound message may be and still get a read
	// receipt when its conversation is opened.
	readWindow = 7 * 24 * time.Hour
	// fetchMax is how many profile fetches run in the background at once.
	fetchMax = 4
)

// profilesFetch starts a background fetch of each profile in pks the cache
// lacks or holds stale, and reports whether any of them has none yet.
func (s *pageState) profilesFetch(api Visor, pks []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fetching == nil {
		s.fetching = map[string]bool{}
		s.fetchSlots = make(chan struct{}, fetchMax)
	}
	missing := false
	for _, hex := range pks {
		e, cached := s.profiles[hex]
		if !cached {
			missing = true
		}
		var pk cipher.PubKey
		if s.fetching[hex] || (cached && e.fresh()) || pk.Set(hex) != nil {
			continue
		}
		s.fetching[hex] = true
		go func() {
			s.fetchSlots <- struct{}{}
			s.profile(api, pk)
			<-s.fetchSlots
			s.mu.Lock()
			delete(s.fetching, hex)
			s.mu.Unlock()
		}()
	}
	return missing
}

// profileName is a cached profile name, without fetching.
func (s *pageState) profileName(pk string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.profiles[pk]; ok && e.ok {
		return e.p.Name
	}
	return ""
}

// profile is pk's profile, fetched when the cache has none or it is stale.
func (s *pageState) profile(api Visor, pk cipher.PubKey) (visorapi.Profile, bool) {
	s.mu.Lock()
	e, ok := s.profiles[pk.Hex()]
	s.mu.Unlock()
	if ok && e.fresh() {
		return e.p, e.ok
	}
	p, err := api.ProfileFetch(pk)
	e = cachedProfile{p: p, ok: err == nil, at: time.Now()}
	s.mu.Lock()
	if s.profiles == nil {
		s.profiles = map[string]cachedProfile{}
	}
	s.profiles[pk.Hex()] = e
	s.mu.Unlock()
	return e.p, e.ok
}

// unread picks the ids of inbound messages not yet acknowledged and marks
// them as acknowledged.
func (s *pageState) unread(ms []ui2.ChatMsg) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.read == nil || len(s.read) > readMax {
		s.read = map[string]bool{}
	}
	var ids []string
	for _, m := range ms {
		if m.Outgoing || m.ID == "" || m.Pair || m.Deleted || s.read[m.ID] || time.Since(m.TS) > readWindow {
			continue
		}
		s.read[m.ID] = true
		ids = append(ids, m.ID)
	}
	return ids
}

// DataURI decodes a base64 image data URI.
func DataURI(s string) (string, []byte, bool) {
	head, body, ok := strings.Cut(strings.TrimPrefix(s, "data:"), ",")
	if !ok || !strings.HasPrefix(s, "data:image/") || !strings.HasSuffix(head, ";base64") {
		return "", nil, false
	}
	b, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return "", nil, false
	}
	return strings.TrimSuffix(head, ";base64"), b, true
}
