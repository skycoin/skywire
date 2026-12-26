// Package visor pkg/visor/embedded_resolver_tls.go c3-vis-core
// TLS MITM helpers for EmbeddedDmsgWeb and EmbeddedSkynetWeb. A failed CA load is not
// fatal and leaves the resolver in non-MITM mode. See pkg/skynetca for the trust model.
package visor

import (
	"errors"
	"fmt"

	"github.com/skycoin/skywire/pkg/dmsgweb"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skynetca"
	"github.com/skycoin/skywire/pkg/skynetweb"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// wireSkynetTLSMITM loads a LeafMinter into cfg from the configured CA paths. On error
// cfg is left untouched, so the resolver runs without MITM.
func wireSkynetTLSMITM(cfg *skynetweb.Config, vcfg *visorconfig.SkynetWebConfig, log *logging.Logger) error {
	if vcfg.TLSCAPath == "" || vcfg.TLSCAKeyPath == "" {
		return errors.New("tls_ca_path and tls_ca_key_path must both be set")
	}
	ca, key, err := skynetca.LoadCA(vcfg.TLSCAPath, vcfg.TLSCAKeyPath)
	if err != nil {
		return fmt.Errorf("load CA: %w", err)
	}
	cfg.TLSMITM = true
	cfg.TLSPort = vcfg.TLSPort
	cfg.TLSUpstreamPort = vcfg.TLSUpstreamPort
	cfg.LeafMinter = skynetca.NewMinter(ca, key, skynetca.LeafOptions{})
	log.WithField("ca_fingerprint", skynetca.Fingerprint(ca)).
		Info("skynetweb TLS MITM enabled")
	return nil
}

// wireDmsgTLSMITM is the dmsgweb counterpart of wireSkynetTLSMITM.
func wireDmsgTLSMITM(cfg *dmsgweb.Config, vcfg *visorconfig.DmsgWebConfig, log *logging.Logger) error {
	if vcfg.TLSCAPath == "" || vcfg.TLSCAKeyPath == "" {
		return errors.New("tls_ca_path and tls_ca_key_path must both be set")
	}
	ca, key, err := skynetca.LoadCA(vcfg.TLSCAPath, vcfg.TLSCAKeyPath)
	if err != nil {
		return fmt.Errorf("load CA: %w", err)
	}
	cfg.TLSMITM = true
	cfg.TLSPort = vcfg.TLSPort
	cfg.TLSUpstreamPort = vcfg.TLSUpstreamPort
	cfg.LeafMinter = skynetca.NewMinter(ca, key, skynetca.LeafOptions{})
	log.WithField("ca_fingerprint", skynetca.Fingerprint(ca)).
		Info("dmsgweb TLS MITM enabled")
	return nil
}
