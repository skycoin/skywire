// Package dmsg pkg/dmsg/dmsg/util.go c1-net-dmsg
package dmsg

import (
	"bytes"
	"context"
	"encoding/gob"
)

func awaitDone(ctx context.Context, done chan struct{}) {
	select {
	case <-ctx.Done():
	case <-done:
	}
}

func isClosed(done chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

/* Gob IO */

func encodeGob(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func decodeGob(v any, b []byte) error {
	// gosec G709 does not apply, as b is a gob frame from a Noise-authenticated session.
	return gob.NewDecoder(bytes.NewReader(b)).Decode(v) //nolint:gosec // G709: gob frame over Noise-authenticated dmsg session, fixed internal decode target
}
