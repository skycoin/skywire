// Package visor pkg/visor/api_skynet.go c3-vis-core
package visor

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// skynetHTTPHost is the Host of a request, which names the site on a visor with
// several, and is the dialed address without a Host header.
func skynetHTTPHost(req visorapi.SkynetHTTPRequest) string {
	for k, v := range req.Header {
		if strings.EqualFold(k, "Host") && v != "" {
			return v
		}
	}
	return fmt.Sprintf("%s:%d", req.PK.Hex(), req.Port)
}

// SkynetHTTP performs an HTTP request over skynet using the visor's router.
func (v *Visor) SkynetHTTP(req visorapi.SkynetHTTPRequest) (*visorapi.SkynetHTTPResponse, error) {
	if v.router == nil {
		return nil, fmt.Errorf("router not available")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Dial with the browse's ladder (direct, 1-hop relay, multihop) so fetches can use the visor
	// relay. DialSkynet does the handshake.
	dialer := &routerSkynetDialer{
		router:       v.router,
		localPK:      v.conf.PK,
		log:          v.log,
		tpM:          v.tpM,
		skynetMuxPtr: &v.skynetFwdMux,
	}
	conn, err := dialer.DialSkynet(ctx, req.PK, req.Port, nil)
	if err != nil {
		return nil, fmt.Errorf("skynet dial failed: %w", err)
	}
	defer conn.Close() //nolint:errcheck,gosec

	// Build HTTP request
	method := req.Method
	if method == "" {
		method = "GET"
	}
	path := req.Path
	if path == "" {
		path = "/"
	}

	var bodyReader io.Reader
	if len(req.Body) > 0 {
		bodyReader = bytes.NewReader(req.Body)
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, path, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	httpReq.Host = skynetHTTPHost(req)
	// This is a new stream, so apply the clearnet header policy and drop hop-by-hop headers.
	applyBrowseHeaders(httpReq, req.Header)

	// Send request
	if err := httpReq.Write(conn); err != nil {
		return nil, fmt.Errorf("request write failed: %w", err)
	}

	// Read response
	resp, err := http.ReadResponse(bufio.NewReader(conn), httpReq)
	if err != nil {
		return nil, fmt.Errorf("response read failed: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	headers := make(map[string]string)
	for k := range resp.Header {
		headers[k] = resp.Header.Get(k)
	}

	return &visorapi.SkynetHTTPResponse{
		StatusCode: resp.StatusCode,
		Status:     resp.Status,
		Header:     headers,
		Body:       body,
	}, nil
}
