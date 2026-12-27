// Package clilog cmd/skywire-cli/commands/log/dmsghttp_client.go c4-vis-cli
//
// Shared dmsg bootstrap and HTTP client for the per-visor survey-whitelist endpoints.
// The CLI's PK is what gets allowlisted, so the SK only selects which PK we authenticate as.
package clilog

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgboot"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// resolveSurveySK picks the CLI identity from --sk, DMSGCURL_SK, survey_client_sk in
// skywire.json, then an ephemeral key. It also returns a label naming the source.
func resolveSurveySK() (cipher.SecKey, string) {
	var zero cipher.SecKey
	if sk != zero {
		return sk, "--sk flag"
	}
	if env := cmdutil.Getenv("DMSGCURL_SK"); env != "" {
		var k cipher.SecKey
		if err := k.Set(env); err == nil {
			return k, "DMSGCURL_SK env"
		}
	}
	// This is the file the visor reads. A missing file or field silently falls back to ephemeral.
	if conf, err := visorconfig.ReadFile(visorconfig.SkywireConfig()); err == nil && conf != nil && conf.SurveyClientSK != "" {
		var k cipher.SecKey
		if err := k.Set(conf.SurveyClientSK); err == nil {
			return k, "skywire.json survey_client_sk"
		}
	}
	_, fresh := cipher.GenerateKeyPair()
	return fresh, "ephemeral"
}

// dmsgHTTPClient returns a pooled HTTP client over dmsg. Callers must defer the cleanup.
// timeout is per request, zero is unbounded. CPU profiles can take 30s or more.
func dmsgHTTPClient(ctx context.Context, timeout time.Duration) (*http.Client, func(), error) {
	log := logging.MustGetLogger("log-cli")
	resolvedSK, source := resolveSurveySK()
	pk, err := resolvedSK.PubKey()
	if err != nil {
		// Fall back to an ephemeral key instead of failing. The remote's whitelist rejection
		// is more informative than dying here.
		pk, resolvedSK = cipher.GenerateKeyPair()
		source = "ephemeral (PK derivation failed)"
	}
	log.WithField("source", source).WithField("local_pk", pk.String()).Debug("Resolved survey-whitelist identity for CLI request")

	// Default to dmsg-only discovery; plain HTTP only when the
	// operator explicitly overrides --dmsg-disc to a custom URL.
	httpURL, dmsgURL := dmsgDiscArgs(dmsgDiscURL)
	bootstrap, err := dmsgboot.BootstrapDmsg(ctx, log, pk, resolvedSK, dmsg.Prod.DmsgServers, httpURL, dmsgURL, "")
	if err != nil {
		return nil, func() {}, fmt.Errorf("dmsg bootstrap: %w", err)
	}

	hc := &http.Client{
		Transport: dmsghttp.MakeHTTPTransport(ctx, bootstrap.Client),
		Timeout:   timeout,
	}
	cleanup := func() {
		hc.CloseIdleConnections()
		bootstrap.Close()
	}
	return hc, cleanup, nil
}

// fetchSurveyEndpoint streams dmsg://<pk>:80/<path> to w, as profiles and logs can be
// megabytes. Non-200 is an error with the status code (401 whitelist, 404 missing file).
func fetchSurveyEndpoint(ctx context.Context, hc *http.Client, pk cipher.PubKey, path string, w io.Writer) error {
	target := fmt.Sprintf("dmsg://%s:80%s", pk, path)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	resp, err := hc.Do(req) //nolint:gosec
	if err != nil {
		return fmt.Errorf("dmsghttp dial: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("dmsg://%s%s returned status %d (401 = this key is not allowed there; 404 = endpoint missing on this visor)", pk, path, resp.StatusCode)
	}
	if _, err := io.Copy(w, resp.Body); err != nil {
		return fmt.Errorf("copy body: %w", err)
	}
	return nil
}

// fetchSurveyJSON is fetchSurveyEndpoint for JSON. It decodes into the pointer v.
func fetchSurveyJSON(ctx context.Context, hc *http.Client, pk cipher.PubKey, path string, v any) error {
	return doSurveyJSON(ctx, hc, http.MethodGet, pk, path, v)
}

// doSurveyJSON is fetchSurveyJSON with a chosen method, for endpoints that change state.
// A non-200 error carries the start of the body, where the visor says what it rejected.
func doSurveyJSON(ctx context.Context, hc *http.Client, method string, pk cipher.PubKey, path string, v any) error {
	target := fmt.Sprintf("dmsg://%s:80%s", pk, path)
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	resp, err := hc.Do(req) //nolint:gosec
	if err != nil {
		return fmt.Errorf("dmsghttp dial: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512)) //nolint:errcheck
		return fmt.Errorf("%s dmsg://%s%s returned status %d: %s", method, pk, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("decode JSON: %w", err)
	}
	return nil
}

// parseTargetPK parses the positional public key, so bad input gets the same hint everywhere.
func parseTargetPK(arg string) (cipher.PubKey, error) {
	var pk cipher.PubKey
	if err := pk.Set(arg); err != nil {
		return cipher.PubKey{}, fmt.Errorf("invalid visor PK %q: %w", arg, err)
	}
	return pk, nil
}

// _ keeps deployment imported because the bootstrap path needs it.
var _ = deployment.Prod
