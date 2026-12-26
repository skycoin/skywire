// Package dmsghttp pkg/dmsg/dmsghttp/http.go c1-net-dmsg
package dmsghttp

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

// ListenAndServe serves http over dmsg
func ListenAndServe(ctx context.Context, _ cipher.SecKey, a http.Handler, _ disc.APIClient, dmsgPort uint16,
	dmsgC *dmsg.Client, log *logging.Logger) error {

	lis, err := dmsgC.Listen(dmsgPort)
	if err != nil {
		return fmt.Errorf("dmsg listen on port %d: %w", dmsgPort, err)
	}

	log.WithField("dmsg_addr", fmt.Sprintf("dmsg://%v", lis.Addr().String())).
		Debug("Serving...")
	srv := &http.Server{
		// ReadTimeout covers headers and body. A short one cut slow registration POSTs on congested
		// streams. ReadHeaderTimeout still bounds slowloris.
		ReadTimeout: 30 * time.Second,
		// WriteTimeout covers handler and response. Heavy endpoints such as GET /uptimes need more
		// than a few seconds, or the client reads EOF. Keep it below IdleTimeout.
		WriteTimeout: 30 * time.Second,
		// IdleTimeout must exceed the 60s refresh cadence, or each call does a new handshake and
		// pins CPU. Keep it below dmsg.StreamIdleTimeout so the server closes first.
		IdleTimeout:       dmsg.StreamIdleTimeout - 5*time.Second,
		ReadHeaderTimeout: 3 * time.Second,
		MaxHeaderBytes:    1 << 14, // 16KB
		Handler:           a,
	}

	done := make(chan struct{})
	go func() { //nolint:gosec
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := srv.Shutdown(shutdownCtx); err != nil {
				log.WithError(err).Debug("Closing the connections that are left")
				srv.Close() //nolint:errcheck,gosec
			}
		case <-done:
		}
	}()

	err = srv.Serve(lis)
	close(done)
	return err
}
