package visor

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skymail"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ui2MailboxAPI is the fake API with its mail calls answered by a real
// mailbox in a temp dir, through the same control surface the visor uses.
type ui2MailboxAPI struct {
	*ui2FakeAPI
	ctl skymail.Control
}

func (a *ui2MailboxAPI) MailStatus() (*visorapi.MailStatus, error) {
	s, err := a.ctl.Status()
	if err != nil {
		return nil, err
	}
	return &visorapi.MailStatus{Enabled: true, Running: true, Address: s.Address, Unread: s.Unread, Total: s.Total}, nil
}

func (a *ui2MailboxAPI) MailList(folder string) ([]skymail.Summary, error) {
	return a.ctl.List(folder)
}

func (a *ui2MailboxAPI) MailRead(folder, id string) (*skymail.Rendered, error) {
	return a.ctl.Read(folder, id)
}

func (a *ui2MailboxAPI) MailMarkUnread(folder, id string) error {
	return a.ctl.MarkUnread(folder, id)
}

// idleListener accepts nothing, so the test mailbox only takes mail it
// sends to itself.
type idleListener struct {
	once sync.Once
	done chan struct{}
}

func (l *idleListener) Accept() (net.Conn, error) { <-l.done; return nil, net.ErrClosed }
func (l *idleListener) Close() error              { l.once.Do(func() { close(l.done) }); return nil }
func (l *idleListener) Addr() net.Addr            { return &net.TCPAddr{} }

// newUI2Mailbox starts a real mailbox and returns the UI2 server for it and
// a function that mails it a message.
func newUI2Mailbox(t *testing.T) (string, *ui2MailboxAPI, func(subject string)) {
	t.Helper()
	pk, sk := cipher.GenerateKeyPair()
	svc, err := skymail.StartService(context.Background(), skymail.ServiceConfig{
		Host: skymail.Host{
			PK: pk,
			Listen: func(network string) (net.Listener, error) {
				if network != skymail.NetDmsg {
					return nil, errors.New("no skynet here")
				}
				return &idleListener{done: make(chan struct{})}, nil
			},
			Sealer: skymail.KeySealer(sk),
		},
		Dir: t.TempDir(),
	})
	require.NoError(t, err)
	t.Cleanup(svc.Close)
	h := svc.Handler("")
	api := &ui2MailboxAPI{ui2FakeAPI: &ui2FakeAPI{}, ctl: skymail.Control{Do: func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Result(), nil
	}}}
	send := func(subject string) {
		t.Helper()
		res, err := api.ctl.Send(skymail.Outgoing{To: []string{"me@" + pk.DNSLabel() + ".skynet"}, Subject: subject, Body: "hello"})
		require.NoError(t, err)
		require.Equal(t, "local", res.Recipients[0].Via)
	}
	return newUI2FakeServer(t, api), api, send
}

// ui2MailUnreadCount is the unread count the mailbox reports.
func ui2MailUnreadCount(t *testing.T, api *ui2MailboxAPI) int {
	t.Helper()
	st, err := api.MailStatus()
	require.NoError(t, err)
	return st.Unread
}

// TestUI2MailReadAndUnread follows one message through a real mailbox: new
// mail lists as unread, opening it marks it read, and "Mark as unread" undoes
// that. The inbox tab's count follows each step.
func TestUI2MailReadAndUnread(t *testing.T) {
	base, api, send := newUI2Mailbox(t)
	send("first")
	list, err := api.MailList("INBOX")
	require.NoError(t, err)
	require.Len(t, list, 1)
	id := list[0].ID

	_, body := ui2HX(t, http.MethodGet, base+"/mail", "", "")
	require.Contains(t, body, `class="row unread"`)
	require.Contains(t, body, `class="mail-dot"`)
	require.Contains(t, body, `<span class="mail-count">1</span>`)
	require.Equal(t, 1, ui2MailUnreadCount(t, api))

	// Listing the folder again does not mark anything read.
	_, body = ui2HX(t, http.MethodGet, base+"/mail/list?folder=INBOX", "", "")
	require.Contains(t, body, `class="row unread"`)

	_, body = ui2HX(t, http.MethodGet, base+"/mail/message?folder=INBOX&id="+id, "", "")
	require.Contains(t, body, "hello")
	require.Contains(t, body, "/mail/unread?folder=INBOX&amp;id="+id)
	require.NotContains(t, body, `class="mail-count"`)
	require.Equal(t, 0, ui2MailUnreadCount(t, api))

	_, body = ui2HX(t, http.MethodGet, base+"/mail", "", "")
	require.Contains(t, body, `class="row read"`)
	require.NotContains(t, body, `class="mail-dot"`)

	_, body = ui2HX(t, http.MethodPost, base+"/mail/unread?folder=INBOX&id="+id, "", "")
	require.Contains(t, body, "Marked as unread.")
	require.Contains(t, body, `class="row unread"`)
	require.Contains(t, body, `<span class="mail-count">1</span>`)
	require.Equal(t, 1, ui2MailUnreadCount(t, api))

	// Sent copies are filed read and never show the unread marks.
	_, body = ui2HX(t, http.MethodGet, base+"/mail/list?folder=Sent", "", "")
	require.Contains(t, body, "first")
	require.NotContains(t, body, `class="mail-dot"`)
	require.NotContains(t, body, "row unread")

	_, body = ui2HX(t, http.MethodPost, base+"/mail/unread?folder=INBOX&id=nope", "", "")
	require.Contains(t, body, "no such message")
}
