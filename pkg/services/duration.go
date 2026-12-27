// Package services pkg/services/duration.go c3-vis-appsvc
//
// Duration marshals as a string like "2m" and also reads a number, unlike time.Duration. It
// copies visorconfig.Duration to avoid importing all of visorconfig.
package services

import (
	"encoding/json"
	"errors"
	"time"
)

// Duration is a JSON-friendly wrapper around time.Duration.
type Duration time.Duration

// MarshalJSON renders as a Go-style duration string ("2m").
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// UnmarshalJSON accepts a duration string such as "2m" or a number of nanoseconds.
func (d *Duration) UnmarshalJSON(b []byte) error {
	if len(b) == 0 {
		*d = 0
		return nil
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	switch value := v.(type) {
	case float64:
		*d = Duration(time.Duration(value))
		return nil
	case string:
		tmp, err := time.ParseDuration(value)
		if err != nil {
			return err
		}
		*d = Duration(tmp)
		return nil
	default:
		return errors.New("services: invalid duration")
	}
}

// Std returns the wrapped value as the standard time.Duration so
// callers don't have to repeat the type assertion.
func (d Duration) Std() time.Duration { return time.Duration(d) }
