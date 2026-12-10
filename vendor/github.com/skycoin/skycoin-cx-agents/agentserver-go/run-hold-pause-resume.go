package agentserver

import (
	"context"
	"net/http"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
)

// holdAt holds a model request or tool run of the run at boundary until
// the run is resumed. A hold past -hold-seconds ends the turn's process,
// which makes the run checkpointed (design 3.2).
func (s *server) holdAt(ctx context.Context, r *run, boundary, reason string) error {
	s.mu.Lock()
	live := r.turn
	if live == nil || live.interrupt != "" {
		s.mu.Unlock()
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s has no turn in its process", r.record.Identifier)
	}
	release := make(chan struct{})
	r.release = release
	r.record.State = api.RunStatePaused
	r.record.Boundary = boundary
	r.record.Reason = reason
	s.runSave(r)
	r.changeSignal()
	s.mu.Unlock()
	s.stateEvent(r, "paused", boundary+" "+reason)
	hold := time.NewTimer(time.Duration(s.options.holdSeconds) * time.Second)
	defer hold.Stop()
	select {
	case <-release:
	case <-hold.C:
		s.turnInterrupt(r, api.ReasonHoldLimit)
	case <-ctx.Done():
		s.turnInterrupt(r, api.ReasonHoldLimit)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.release == release {
		r.release = nil
	}
	if live.interrupt != "" {
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s: the turn ended at the hold (%s)", r.record.Identifier, live.interrupt)
	}
	r.record.State = api.RunStateRunning
	r.record.Boundary = ""
	r.record.Reason = ""
	s.runSave(r)
	r.changeSignal()
	go s.stateEvent(r, "resumed", boundary)
	return nil
}

// holdRelease lets a held request go. The caller holds s.mu.
func (s *server) holdRelease(r *run) {
	if r.release != nil {
		close(r.release)
		r.release = nil
	}
}

// boundaryWait holds a model request or tool run of a run that was asked
// to pause.
func (s *server) boundaryWait(ctx context.Context, r *run, boundary string) error {
	s.mu.Lock()
	asked := r.pauseAsked
	stop := r.stopAsked
	s.mu.Unlock()
	if stop {
		s.turnInterrupt(r, api.ReasonUser)
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s was stopped", r.record.Identifier)
	}
	if !asked {
		return nil
	}
	return s.holdAt(ctx, r, boundary, api.ReasonUser)
}

// costLimitWait holds a model request that would be forwarded while the
// run has spent its max_cost_usd, until resume raises the limit.
func (s *server) costLimitWait(r *run) error {
	for {
		s.mu.Lock()
		limit := r.record.MaxCostUSD
		spent := r.record.Totals.CostUSD
		if r.turn != nil {
			spent += r.turn.totals.CostUSD
		}
		s.mu.Unlock()
		if limit <= 0 || spent < limit {
			return nil
		}
		if err := s.holdAt(context.Background(), r, api.BoundaryModel, api.ReasonCostLimit); err != nil {
			return err
		}
	}
}

func (s *server) runResume(w http.ResponseWriter, r *http.Request) error {
	var request api.RunResume
	if err := jsonRead(r, &request); err != nil {
		return err
	}
	s.mu.Lock()
	found, err := s.runFindLocked(r.PathValue("run"))
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if request.MaxCostUSD != nil {
		if *request.MaxCostUSD < 0 {
			s.mu.Unlock()
			return api.ErrorMake(api.CodeRequestInvalid, "max_cost_usd is negative")
		}
		found.record.MaxCostUSD = *request.MaxCostUSD
	}
	resumed, err := s.runResumeLocked(found)
	answer := runCopy(found)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if resumed != nil {
		resumed()
	}
	return jsonWrite(w, http.StatusOK, answer)
}

// runResumeLocked resumes a paused, pausing or checkpointed run. It may
// return work to do after the lock is let go.
func (s *server) runResumeLocked(found *run) (func(), error) {
	switch {
	case found.release != nil:
		found.pauseAsked = false
		s.holdRelease(found)
	case found.record.State == api.RunStatePausing:
		found.pauseAsked = false
		found.record.State = api.RunStateRunning
	case found.record.State == api.RunStatePaused && found.turn == nil:
		found.pauseAsked = false
		found.record.State = api.RunStateIdle
		found.record.Boundary = ""
		found.record.Reason = ""
	case found.record.State == api.RunStateCheckpointed:
		return s.checkpointResumeLocked(found)
	default:
		return nil, api.ErrorMake(api.CodeRunStateInvalid, "run %s is %s, nothing to resume", found.record.Identifier, found.record.State)
	}
	found.changeSignal()
	return nil, s.runSave(found)
}

// checkpointResumeLocked reruns the interrupted turn of a checkpointed run
// from its start snapshot (design 3.2). Its model requests are answered from
// the cache while they repeat the ones made before.
func (s *server) checkpointResumeLocked(found *run) (func(), error) {
	n := len(found.record.Turns)
	if n == 0 || !found.record.Turns[n-1].Interrupted {
		found.record.State = api.RunStateIdle
		found.record.Reason = ""
		found.changeSignal()
		return nil, s.runSave(found)
	}
	if err := s.runSlotTakeLocked(found.record.Sandbox, found.record.Identifier); err != nil {
		return nil, err
	}
	if err := s.turnRerunLocked(found, n); err != nil {
		return nil, err
	}
	return func() { go s.turnRun(found, n) }, nil
}

// runPause asks a running run to hold at its next host boundary. An idle
// run is paused at once, at the turn boundary.
func (s *server) runPause(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	found, err := s.runFindLocked(r.PathValue("run"))
	if err != nil {
		return err
	}
	if found.record.Mode == api.ModeReplay {
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is a replay, it reads its tape and needs no pause", found.record.Identifier)
	}
	switch found.record.State {
	case api.RunStateRunning:
		found.pauseAsked = true
		found.record.State = api.RunStatePausing
	case api.RunStatePausing, api.RunStatePaused:
		found.pauseAsked = found.turn != nil
	case api.RunStateIdle:
		found.record.State = api.RunStatePaused
		found.record.Boundary = api.BoundaryTurn
		found.record.Reason = api.ReasonUser
	default:
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is %s, nothing to pause", found.record.Identifier, found.record.State)
	}
	found.changeSignal()
	if err := s.runSave(found); err != nil {
		return err
	}
	return jsonWrite(w, http.StatusOK, runCopy(found))
}
