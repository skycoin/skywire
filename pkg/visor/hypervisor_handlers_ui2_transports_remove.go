// Package visor pkg/visor/hypervisor_handlers_ui2_transports_remove.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// A removed transport can be the one that carries the hypervisor's own connection. The
// visor then calls back over another path, which these handlers wait for.

var (
	// ui2VisorReturnWait is how long a visor may take to call back.
	ui2VisorReturnWait = 15 * time.Second
	// ui2VisorReturnPoll is how often to look for its new connection.
	ui2VisorReturnPoll = 250 * time.Millisecond
)

const (
	// ui2VisorReturnAsk bounds one question over a connection that may be dead.
	ui2VisorReturnAsk = 5 * time.Second
	// ui2TransportsRemoveLimit leaves time to answer before writeAnswerTimeout.
	ui2TransportsRemoveLimit = time.Minute
)

// ui2TransportsRemove removes the transport of the path, or without one all that match the
// search. It takes longer than withCtx allows when the visor has to call back.
func (hv *Hypervisor) ui2TransportsRemove() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, ok := hv.ui2VisorCtx(w, r)
		if !ok {
			return
		}
		if ctx.rec != nil {
			// A removal cannot wait for an offline visor, which the empty record says.
			hv.parkOrRefuse(w, r, ctx, func(http.ResponseWriter, *http.Request, *httpCtx) {})
			return
		}
		// Checks the ID first, so that a bad one is a bad request.
		if r.PathValue("tid") != "" {
			if _, err := uuidFromParam(r, "tid"); err != nil {
				httputil.WriteJSON(w, r, http.StatusBadRequest, err)
				return
			}
		}
		pk, err := pkFromParam(r)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		limit, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), ui2TransportsRemoveLimit)
		defer cancel()
		ids, err := ui2TransportsToRemove(hv, ctx, r)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		if err := hv.ui2TransportsDrop(limit, ctx, pk, ids); err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, errors.New(hv.ui2ErrorText(r, err)))
			return
		}
		t, listErr := hv.ui2LoadTransports(ctx, r)
		if t.Err != "" && ctx.remote {
			// The connection can also end just after the last answer.
			if _, ok := hv.ui2VisorReturn(limit, ctx, pk); ok {
				t, listErr = hv.ui2LoadTransports(ctx, r)
			}
		}
		hv.ui2TransportsWritten(w, r, t, listErr, "transports.deleted")
	}
}

// ui2TransportsToRemove lists the transports that the request asks to remove, with those
// to this hypervisor last, since one of them may carry its connection.
func ui2TransportsToRemove(hv *Hypervisor, ctx *httpCtx, r *http.Request) ([]uuid.UUID, error) {
	if r.PathValue("tid") != "" {
		id, err := uuidFromParam(r, "tid")
		return []uuid.UUID{id}, err
	}
	tps, err := ctx.API.Transports(nil, nil, false)
	if err != nil {
		return nil, err
	}
	hosts := hv.ui2HostNames()
	t := ui2.TransportsOf(r.PathValue("pk"), tps, nil)
	for i := range t.List {
		t.List[i].Host = hosts[t.List[i].Remote]
	}
	t.Select(ui2.ParseListQuery(r.FormValue))
	var ids, own []uuid.UUID
	for _, tp := range tps {
		switch {
		case tp == nil || !slices.Contains(t.Matched, tp.ID.String()):
		case tp.Remote == hv.c.PK:
			own = append(own, tp.ID)
		default:
			ids = append(ids, tp.ID)
		}
	}
	return append(ids, own...), nil
}

// ui2TransportsDrop removes ids. When the connection is lost, it goes on over the visor's
// next one, and ctx then holds that.
func (hv *Hypervisor) ui2TransportsDrop(limit context.Context, ctx *httpCtx, pk cipher.PubKey, ids []uuid.UUID) error {
	var refused []error
	var unsure []uuid.UUID
	for _, id := range ids {
		err := hv.ui2TransportDrop(limit, ctx, pk, id)
		switch {
		case err == nil:
		case !ui2ConnectionLost(ctx, err):
			refused = append(refused, err)
		default:
			listed, ok := hv.ui2VisorReturn(limit, ctx, pk)
			if !ok {
				return errUI2TransportsUnchecked
			}
			if slices.Contains(listed, id) {
				// The call may not have reached the visor, so ask once more.
				if err := hv.ui2TransportDrop(limit, ctx, pk, id); err != nil {
					unsure = append(unsure, id)
				}
			}
		}
	}
	if len(unsure) > 0 {
		listed, ok := hv.ui2VisorReturn(limit, ctx, pk)
		if !ok {
			return errUI2TransportsUnchecked
		}
		for _, id := range unsure {
			if slices.Contains(listed, id) {
				return errUI2TransportsUndone
			}
		}
	}
	return errors.Join(refused...)
}

// ui2TransportDrop removes one transport. It gives up early when the visor has already
// called back, since an answer over the old connection will not come then.
func (hv *Hypervisor) ui2TransportDrop(limit context.Context, ctx *httpCtx, pk cipher.PubKey, id uuid.UUID) error {
	api := ctx.API
	answer := make(chan error, 1)
	go func() { answer <- api.RemoveTransport(id) }()
	look := time.NewTicker(ui2VisorReturnPoll)
	defer look.Stop()
	for {
		select {
		case err := <-answer:
			return err
		case <-limit.Done():
			return limit.Err()
		case <-look.C:
			if conn, ok := hv.visorConn(pk); ok && ctx.remote && conn.API != api {
				return io.ErrUnexpectedEOF
			}
		}
	}
}

// ui2ConnectionLost reports whether err is the end of the connection and not an answer of
// the visor. A sub-hypervisor passes its own on as text.
func ui2ConnectionLost(ctx *httpCtx, err error) bool {
	if !ctx.remote {
		return false
	}
	if _, ok := errors.AsType[rpc.ServerError](err); !ok {
		return true
	}
	for _, end := range []error{io.ErrUnexpectedEOF, rpc.ErrShutdown, context.DeadlineExceeded} {
		if strings.Contains(err.Error(), end.Error()) {
			return true
		}
	}
	return false
}

// ui2VisorReturn waits for a connection over which the visor answers, puts it in ctx and
// returns the IDs of the visor's transports.
func (hv *Hypervisor) ui2VisorReturn(limit context.Context, ctx *httpCtx, pk cipher.PubKey) ([]uuid.UUID, bool) {
	wait, cancel := context.WithTimeout(limit, ui2VisorReturnWait)
	defer cancel()
	type reply struct {
		conn Conn
		tps  []*visorapi.TransportSummary
		err  error
	}
	for {
		answer := make(chan reply, 1)
		go func() {
			conn, ok := hv.visorConn(pk)
			if !ok {
				conn, ok = hv.proxiedVisorConn(pk)
			}
			if !ok || conn.API == nil {
				answer <- reply{err: errUI2FilesAsleep}
				return
			}
			tps, err := conn.API.Transports(nil, nil, false)
			answer <- reply{conn, tps, err}
		}()
		select {
		case got := <-answer:
			if got.err == nil {
				ctx.Conn = got.conn
				ids := make([]uuid.UUID, 0, len(got.tps))
				for _, tp := range got.tps {
					if tp != nil {
						ids = append(ids, tp.ID)
					}
				}
				return ids, true
			}
		case <-time.After(ui2VisorReturnAsk):
		case <-wait.Done():
			return nil, false
		}
		select {
		case <-time.After(ui2VisorReturnPoll):
		case <-wait.Done():
			return nil, false
		}
	}
}
