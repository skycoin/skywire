// Package vpn pkg/vpn/net.go c3-app-vpn
package vpn

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"
)

// WriteJSONWithTimeout marshals `data` and sends it over the `conn` with the specified write `timeout`.
func WriteJSONWithTimeout(conn net.Conn, data any, timeout time.Duration) error {
	if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return fmt.Errorf("failed to set write deadline: %w", err)
	}

	if err := WriteJSON(conn, data); err != nil {
		return err
	}

	if err := conn.SetWriteDeadline(time.Time{}); err != nil {
		return fmt.Errorf("failed to remove write deadline: %w", err)
	}

	return nil
}

// WriteJSON marshals `data` and sends it over the `conn`.
func WriteJSON(conn net.Conn, data any) error {
	dataBytes, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("error marshaling data: %w", err)
	}

	if _, err := conn.Write(dataBytes); err != nil {
		return fmt.Errorf("error sending data: %w", err)
	}

	return nil
}

// ReadJSONWithTimeout reads portion of data from the `conn` and unmarshals it into `data` with the
// specified read `timeout`.
func ReadJSONWithTimeout(conn net.Conn, data any, timeout time.Duration) error {
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return fmt.Errorf("failed to set read deadline: %w", err)
	}

	if err := ReadJSON(conn, data); err != nil {
		return err
	}

	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		return fmt.Errorf("failed to remove read deadline: %w", err)
	}

	return nil
}

// ReadJSON reads one JSON message from the `conn` and unmarshals it into `data`.
func ReadJSON(conn net.Conn, data any) error {
	const (
		bufSize = 1024
		maxSize = 256 << 10
	)

	var dataBytes []byte
	buf := make([]byte, bufSize)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return err
		}

		dataBytes = append(dataBytes, buf[:n]...)

		if json.Valid(dataBytes) {
			break
		}
		if len(dataBytes) > maxSize {
			return errors.New("message is too long or is not JSON")
		}
	}

	if err := json.Unmarshal(dataBytes, data); err != nil {
		return fmt.Errorf("error unmarshaling data: %w", err)
	}

	return nil
}
