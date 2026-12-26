// Package routersettings pkg/router/routersettings/shape.go c2-net-routing
//
// The mux.shape grammar (docs/design/mux-shape-axis.md). It lives here because the catalog
// validates it, so it has one definition.
package routersettings

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ShapeAuto leaves the shape to the router, as many tunnels as the app holds, each at
// pool.active_width legs.
const ShapeAuto = "auto"

// ValidateShape is the mux.shape knob's validator: ShapeAuto, or an explicit
// shape ParseShapeSpec accepts.
func ValidateShape(raw string) error {
	if strings.EqualFold(strings.TrimSpace(raw), ShapeAuto) {
		return nil
	}
	_, err := ParseShapeSpec(raw)
	return err
}

// ParseShapeSpec reads "<k>x<n>" or a comma list into per-tunnel leg counts, each at least
// one. ShapeAuto is refused.
func ParseShapeSpec(raw string) ([]int, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return nil, errors.New(`empty shape; want "auto", "<k>x<n>" or a comma list of leg counts`)
	}
	if s == ShapeAuto {
		return nil, fmt.Errorf("%q is not an explicit shape", ShapeAuto)
	}
	if kRaw, nRaw, ok := strings.Cut(s, "x"); ok {
		k, err := shapeInt(kRaw)
		if err != nil {
			return nil, fmt.Errorf("tunnel count: %w", err)
		}
		n, err := shapeInt(nRaw)
		if err != nil {
			return nil, fmt.Errorf("legs per tunnel: %w", err)
		}
		legs := make([]int, k)
		for i := range legs {
			legs[i] = n
		}
		return legs, nil
	}
	parts := strings.Split(s, ",")
	legs := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := shapeInt(p)
		if err != nil {
			return nil, fmt.Errorf("legs per tunnel: %w", err)
		}
		legs = append(legs, n)
	}
	return legs, nil
}

// FormatShapeSpec renders leg counts in the form ParseShapeSpec reads. The empty shape
// renders empty.
func FormatShapeSpec(legs []int) string {
	if len(legs) == 0 {
		return ""
	}
	uniform := true
	for _, n := range legs[1:] {
		if n != legs[0] {
			uniform = false
			break
		}
	}
	if uniform {
		return strconv.Itoa(len(legs)) + "x" + strconv.Itoa(legs[0])
	}
	parts := make([]string, 0, len(legs))
	for _, n := range legs {
		parts = append(parts, strconv.Itoa(n))
	}
	return strings.Join(parts, ",")
}

func shapeInt(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("want a positive integer, got %q", s)
	}
	return n, nil
}
