package transport

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

const (
	version      = 1
	maxRequest   = 64 << 10
	maxResponse  = 1 << 20
	maxSessions  = 2
	ioTimeout    = 5 * time.Second
	callTimeout  = 5 * time.Second
	probeTimeout = 300 * time.Millisecond
)

var errFrameTooLarge = errors.New("frame exceeds size limit")

// Process identifies an application with a live Go Remote listener.
type Process struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
}

type request struct {
	Version int             `json:"version"`
	Op      string          `json:"op"`
	Offset  int             `json:"offset,omitempty"`
	Symbol  string          `json:"symbol,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
}

type response struct {
	Version int               `json:"version"`
	Process *Process          `json:"process,omitempty"`
	Symbols []json.RawMessage `json:"symbols"`
	Next    *int              `json:"next,omitempty"`
	Results json.RawMessage   `json:"results,omitempty"`
	Error   string            `json:"error,omitempty"`
}

func readFrame(r io.Reader, limit int, dst any) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > uint32(limit) {
		return fmt.Errorf("invalid frame size %d (limit %d)", size, limit)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		return err
	}
	return json.Unmarshal(body, dst)
}

func writeFrame(w io.Writer, limit int, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if len(body) > limit {
		return fmt.Errorf("%w: %d bytes exceeds %d", errFrameTooLarge, len(body), limit)
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(body)))
	buf := net.Buffers{header[:], body}
	_, err = buf.WriteTo(w)
	return err
}
