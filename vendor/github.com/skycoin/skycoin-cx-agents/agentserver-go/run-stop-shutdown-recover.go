package agentserver

import (
	"net/http"
	"os"
	"path/filepath"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
)

func (s *server) runStop(w http.ResponseWriter, r *http.Request) error {
	var request api.RunStop
	if err := jsonRead(r, &request); err != nil {
		return err
	}
	s.mu.Lock()
	found, err := s.runFindLocked(r.PathValue("run"))
	if err != nil {
		s.mu.Unlock()
		return err
	}
	live := found.turn
	if live == nil {
		switch found.record.State {
		case api.RunStateIdle, api.RunStateCheckpointed, api.RunStateFailed, api.RunStatePaused:
			found.record.State = api.RunStateStopped
			found.record.Reason = api.ReasonUser
			found.record.Boundary = ""
			found.changeSignal()
			err = s.runSave(found)
		default:
			err = api.ErrorMake(api.CodeRunStateInvalid, "run %s is %s", found.record.Identifier, found.record.State)
		}
		answer := runCopy(found)
		s.mu.Unlock()
		if err != nil {
			return err
		}
		return jsonWrite(w, http.StatusOK, answer)
	}
	// Without -force a stop acts like a pause, then ends the turn at the
	// boundary; a turn already held there ends now.
	held := found.release != nil
	if !request.Force && !held {
		found.stopAsked = true
		found.record.State = api.RunStateStopping
		found.changeSignal()
		s.runSave(found)
	}
	s.mu.Unlock()
	if request.Force || held {
		s.turnInterrupt(found, api.ReasonUser)
	}
	select {
	case <-live.done:
	case <-time.After(30 * time.Second):
	}
	s.mu.Lock()
	answer := runCopy(found)
	s.mu.Unlock()
	return jsonWrite(w, http.StatusOK, answer)
}

// shutdown ends every turn in its process on SIGINT or SIGTERM. Each run
// becomes checkpointed with its folder back at the turn start.
func (s *server) shutdown() {
	s.mu.Lock()
	var waits []chan struct{}
	var lives []*run
	for _, r := range s.runs {
		if r.turn != nil {
			waits = append(waits, r.turn.done)
			lives = append(lives, r)
		}
	}
	s.mu.Unlock()
	for _, r := range lives {
		s.turnInterrupt(r, api.ReasonServerStop)
	}
	deadline := time.After(10 * time.Second)
	for _, done := range waits {
		select {
		case <-done:
		case <-deadline:
			return
		}
	}
}

// runsRecover finds the runs that were active when the server last ended
// and marks them checkpointed, reason server_stop, with the folder back at
// the start of the interrupted turn. It never resumes a run on its own,
// since that can spend money.
func (s *server) runsRecover() error {
	entries, err := os.ReadDir(filepath.Join(s.stateFolder, "runs"))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		runRecord, err := s.runRead(e.Name())
		if err != nil || !api.RunActive(runRecord.State) {
			continue
		}
		r := &run{record: runRecord, changed: make(chan struct{}), updated: time.Now()}
		if runRecord.Mode == api.ModeReplay {
			r.record.State = api.RunStateFailed
		} else {
			r.record.State = api.RunStateCheckpointed
		}
		r.record.Reason = api.ReasonServerStop
		r.record.Boundary = ""
		if n := len(runRecord.Turns); n > 0 {
			t := &r.record.Turns[n-1]
			t.Interrupted = true
			foldersErr := s.turnFoldersEnd(runRecord, n)
			if t.StartSnapshot != "" {
				if err := s.snapshotRestore(runRecord.Sandbox, t.StartSnapshot); err != nil {
					return err
				}
			}
			if foldersErr == nil {
				s.turnFoldersMadeRemove(runRecord, n, func(string) bool { return true })
				os.Remove(s.turnFoldersMadePath(runRecord.Identifier, n))
			}
			liveDir := filepath.Join(s.sandboxFolder(runRecord.Sandbox), runLiveDir(runRecord.Identifier))
			s.turnFilesCollect(runRecord, n, liveDir, ".interrupted")
			os.RemoveAll(liveDir)
			if err := s.turnSave(runRecord.Identifier, *t); err != nil {
				return err
			}
		}
		if err := s.runSave(r); err != nil {
			return err
		}
		s.runs[runRecord.Identifier] = r
	}
	return nil
}
