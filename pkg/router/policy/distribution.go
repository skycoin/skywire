// Package policy pkg/router/policy/distribution.go c2-net-routing
//
// Parses the RouteSpec.Distribution descriptor (RFC #2882) into router.DistributionConfig,
// so pkg/router stays free of the grammar. Lowercase only.
package policy

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/router"
)

// ParseDistribution converts the descriptor. Empty gives DistributionUnset, and the Hook
// treats a parse error as no override rather than failing the dial.
func ParseDistribution(s string) (router.DistributionConfig, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return router.DistributionConfig{Mode: router.DistributionUnset}, nil
	}

	switch s {
	case "auto":
		return router.DistributionConfig{Mode: router.DistributionAuto}, nil
	case "round-robin", "equal":
		return router.DistributionConfig{Mode: router.DistributionRoundRobin}, nil
	case "latency-adaptive", "latency-aware":
		return router.DistributionConfig{Mode: router.DistributionLatencyAdaptive}, nil
	case "capacity", "capacity-weighted":
		return router.DistributionConfig{Mode: router.DistributionCapacity}, nil
	case "ecf":
		return router.DistributionConfig{Mode: router.DistributionECF}, nil
	case "otias":
		return router.DistributionConfig{Mode: router.DistributionOTIAS}, nil
	case "stms":
		return router.DistributionConfig{Mode: router.DistributionSTMS}, nil
	}

	// Prefix-based.
	if name, body, ok := splitDescriptor(s); ok {
		switch name {
		case "weighted":
			return parseWeighted(body)
		case "size-threshold":
			return parseSizeThreshold(body)
		case "sticky":
			return parseSticky(body)
		case "dscp-priority":
			return parseDSCPPriority(body)
		default:
			return router.DistributionConfig{}, fmt.Errorf("unknown distribution descriptor %q", name)
		}
	}
	return router.DistributionConfig{}, fmt.Errorf("malformed distribution descriptor %q", s)
}

// splitDescriptor splits "name: body" and returns ok=false without a colon.
func splitDescriptor(s string) (name, body string, ok bool) {
	before, after, ok := strings.Cut(s, ":")
	if !ok {
		return "", "", false
	}
	return strings.TrimSpace(before), strings.TrimSpace(after), true
}

// parseWeighted parses comma-separated non-negative weights, at least one positive. The
// route side matches them to the leg count.
func parseWeighted(body string) (router.DistributionConfig, error) {
	parts := strings.Split(body, ",")
	weights := make([]float64, 0, len(parts))
	anyPositive := false
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			continue
		}
		w, err := strconv.ParseFloat(t, 64)
		if err != nil {
			return router.DistributionConfig{}, fmt.Errorf("weighted: parse %q: %w", t, err)
		}
		if w < 0 {
			return router.DistributionConfig{}, fmt.Errorf("weighted: weight %g is negative", w)
		}
		if w > 0 {
			anyPositive = true
		}
		weights = append(weights, w)
	}
	if len(weights) == 0 {
		return router.DistributionConfig{}, fmt.Errorf("weighted: empty weight list")
	}
	if !anyPositive {
		return router.DistributionConfig{}, fmt.Errorf("weighted: all weights are zero")
	}
	return router.DistributionConfig{
		Mode:    router.DistributionWeighted,
		Weights: weights,
	}, nil
}

// parseSizeThreshold parses the byte threshold, which must be positive.
func parseSizeThreshold(body string) (router.DistributionConfig, error) {
	t := strings.TrimSpace(body)
	n, err := strconv.Atoi(t)
	if err != nil {
		return router.DistributionConfig{}, fmt.Errorf("size-threshold: parse %q: %w", t, err)
	}
	if n <= 0 {
		return router.DistributionConfig{}, fmt.Errorf("size-threshold: %d is not positive", n)
	}
	return router.DistributionConfig{
		Mode:          router.DistributionSizeThreshold,
		SizeThreshold: n,
	}, nil
}

// parseSticky handles the sticky family, where only "5tuple" is supported so far.
func parseSticky(body string) (router.DistributionConfig, error) {
	t := strings.TrimSpace(body)
	switch t {
	case "5tuple":
		return router.DistributionConfig{Mode: router.DistributionSticky5Tuple}, nil
	case "":
		return router.DistributionConfig{}, fmt.Errorf("sticky: qualifier required (e.g. sticky:5tuple)")
	default:
		return router.DistributionConfig{}, fmt.Errorf("sticky: unknown qualifier %q (only \"5tuple\" supported today)", t)
	}
}

// parseDSCPPriority parses an IPv4 DSCP threshold in decimal or hex, in [1, 63].
func parseDSCPPriority(body string) (router.DistributionConfig, error) {
	t := strings.TrimSpace(body)
	if t == "" {
		return router.DistributionConfig{}, fmt.Errorf("dscp-priority: threshold required")
	}
	var n int64
	var err error
	if strings.HasPrefix(t, "0x") || strings.HasPrefix(t, "0X") {
		n, err = strconv.ParseInt(t[2:], 16, 32)
	} else {
		n, err = strconv.ParseInt(t, 10, 32)
	}
	if err != nil {
		return router.DistributionConfig{}, fmt.Errorf("dscp-priority: parse %q: %w", t, err)
	}
	if n < 1 || n > 63 {
		return router.DistributionConfig{}, fmt.Errorf("dscp-priority: threshold %d out of range [1, 63]", n)
	}
	return router.DistributionConfig{
		Mode:          router.DistributionDSCPPriority,
		DSCPThreshold: int(n),
	}, nil
}
