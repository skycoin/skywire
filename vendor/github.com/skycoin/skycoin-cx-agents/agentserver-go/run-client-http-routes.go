package agentserver

import (
	"context"
	"crypto/subtle"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
	modelbackend "github.com/skycoin/skycoin-cx-agents/modelbackend-go"
)

// requestBytesMost caps a model request or tool input from a run client.
const requestBytesMost = 32 << 20

// runTokenValid accepts a run token on the run client paths of its run.
func (s *server) runTokenValid(r *http.Request, token string) bool {
	rest, found := strings.CutPrefix(r.URL.Path, "/v1/runs/")
	if !found || r.Method != http.MethodPost {
		return false
	}
	runIdentifier, operation, found := strings.Cut(rest, "/client/")
	if !found {
		return false
	}
	known := false
	for _, route := range api.RunClientRoutes {
		if strings.HasSuffix(route.Path, "/client/"+operation) {
			known = true
		}
	}
	if !known {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.runs[runIdentifier]
	return active != nil && active.token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(active.token)) == 1
}

// runClientRun finds the run of a run client request. The gate has
// checked the token; this checks that the run still has a turn.
func (s *server) runClientRun(r *http.Request) (*run, error) {
	found, err := s.runFind(r.PathValue("run"))
	if err != nil {
		return nil, err
	}
	return found, s.runClientTurnCheck(found)
}

// runClientTurnCheck refuses a run client call of a run with no turn.
func (s *server) runClientTurnCheck(found *run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if found.turn == nil {
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s has no turn in its process", found.record.Identifier)
	}
	return nil
}

// runClientPost answers a model request of the run over HTTP, see
// runClientPostAnswer.
func (s *server) runClientPost(w http.ResponseWriter, r *http.Request) error {
	found, err := s.runClientRun(r)
	if err != nil {
		return err
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, requestBytesMost+1))
	if err != nil {
		return err
	}
	answer, err := s.runClientPostAnswer(r.Context(), found, body)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, err = w.Write(answer)
	return err
}

// runClientPostAnswer answers a model request of the run: the body is the
// request the agent wrote, the answer is the status line and the reply,
// as backendstore post prints them.
func (s *server) runClientPostAnswer(ctx context.Context, found *run, body []byte) ([]byte, error) {
	if len(body) > requestBytesMost {
		return nil, api.ErrorMake(api.CodeTooLarge, "model request is over %d bytes", requestBytesMost)
	}
	if err := s.boundaryWait(ctx, found, api.BoundaryModel); err != nil {
		return nil, err
	}
	// The images the request names are read from the sandbox here, so the
	// agent never carries their bytes (T59).
	var images []modelbackend.Image
	if modelbackend.ImageReferenceHas(body) {
		s.mu.Lock()
		sandbox := found.record.Sandbox
		s.mu.Unlock()
		resolved, read, err := modelbackend.ImageReferencesResolve(body, s.sandboxFolder(sandbox))
		if err != nil {
			answer := fmt.Appendf(nil, "%d\n", http.StatusBadRequest)
			return append(answer, modelbackend.ImageErrorReply(err)...), nil
		}
		body, images = resolved, read
	}
	forwarded, err := s.modelExchange(found, body)
	if err != nil {
		return nil, err
	}
	answer := fmt.Appendln(nil, modelbackend.ProviderReplyStatusLine(forwarded.Status, images, forwarded.RetryAfterSecondsText))
	return append(answer, forwarded.Reply...), nil
}

// runClientTool runs a code tool of the run over HTTP, see
// runClientToolAnswer.
func (s *server) runClientTool(w http.ResponseWriter, r *http.Request) error {
	found, err := s.runClientRun(r)
	if err != nil {
		return err
	}
	input, err := io.ReadAll(io.LimitReader(r.Body, requestBytesMost+1))
	if err != nil {
		return err
	}
	output, err := s.runClientToolAnswer(r.Context(), found, r.URL.Query().Get("name"), input)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, err = io.WriteString(w, output)
	return err
}

// runClientToolAnswer runs code tool name of the run and answers what it
// prints.
func (s *server) runClientToolAnswer(ctx context.Context, found *run, toolName string, input []byte) (string, error) {
	if err := s.boundaryWait(ctx, found, api.BoundaryTool); err != nil {
		return "", err
	}
	return s.toolRun(found, toolName, input)
}

// runClientHead answers the net-head wrapper over HTTP.
func (s *server) runClientHead(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.runClientRun(r); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, err := io.WriteString(w, runClientHeadAnswer())
	return err
}

// runClientHeadAnswer is the server's clock in the form backendstore head
// prints.
func runClientHeadAnswer() string {
	return "ok\n" + time.Now().UTC().Format(http.TimeFormat)
}
