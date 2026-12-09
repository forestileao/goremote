package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"goremote/registry"
)

// ErrDisconnected indicates that a pinned target is gone or its connection broke.
var ErrDisconnected = errors.New("selected Go Remote app disconnected")

var errPeerMismatch = errors.New("socket peer does not match its endpoint")

type session struct {
	ctx  context.Context
	conn net.Conn
	stop func() bool
}

// CallInfo describes the results of a function enabled by the target's call policy.
type CallInfo struct {
	Results  int  `json:"results"`
	HasError bool `json:"has_error,omitempty"`
}

// CatalogEntry is a symbol with optional permission and signature information.
type CatalogEntry struct {
	registry.Symbol
	Call *CallInfo `json:"call,omitempty"`
}

// Target pins the endpoint and peer identity selected by the user.
type Target struct {
	Process
	ep endpoint
}

// Processes lists live same-user Go Remote endpoints, ordered by PID.
func Processes(ctx context.Context) ([]Process, error) {
	targets, err := Targets(ctx)
	var processes []Process
	for _, target := range targets {
		processes = append(processes, target.Process)
	}
	return processes, err
}

// Targets lists live same-user applications with their verified endpoints.
func Targets(ctx context.Context) ([]Target, error) {
	candidates, err := endpoints()
	if err != nil {
		return nil, err
	}
	var targets []Target
	for _, ep := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(targets) > 0 && targets[len(targets)-1].PID == ep.pid {
			continue
		}
		probe, cancel := context.WithTimeout(ctx, probeTimeout)
		client, process, err := openSession(probe, ep)
		if err == nil {
			client.close()
			targets = append(targets, Target{Process: process, ep: ep})
		}
		cancel()
	}
	return targets, ctx.Err()
}

// Catalog fetches and validates all pages from a single live process.
func Catalog(ctx context.Context, pid int) ([]registry.Symbol, error) {
	client, _, err := sessionForPID(ctx, pid)
	if err != nil {
		return nil, err
	}
	defer client.close()
	symbols, err := client.catalog()
	if err != nil {
		return nil, fmt.Errorf("fetch catalog from PID %d: %w", pid, err)
	}
	return symbols, nil
}

// Call invokes one explicitly enabled function in the selected process.
func Call(ctx context.Context, pid int, symbol string, args json.RawMessage) (json.RawMessage, error) {
	client, _, err := sessionForPID(ctx, pid)
	if err != nil {
		return nil, err
	}
	defer client.close()
	return client.call(symbol, args, true)
}

// TargetForPID resolves and verifies an explicitly selected process.
func TargetForPID(ctx context.Context, pid int) (Target, error) {
	client, target, err := sessionForPID(ctx, pid)
	if err == nil {
		client.close()
	}
	return target, err
}

// Catalog retrieves metadata for the pinned process, including enabled calls.
func (t Target) Catalog(ctx context.Context) ([]CatalogEntry, error) {
	client, err := t.open(ctx)
	if err != nil {
		return nil, err
	}
	defer client.close()
	entries, err := fetchCatalog[CatalogEntry](client, true)
	return entries, targetExchangeError(ctx, err)
}

func targetExchangeError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return fmt.Errorf("%w: %w", ErrDisconnected, err)
	}
	return err
}

func (t Target) open(ctx context.Context) (*session, error) {
	client, process, err := openSession(ctx, t.ep)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, errPeerMismatch) {
			return nil, fmt.Errorf("%w: %w", ErrDisconnected, err)
		}
		return nil, fmt.Errorf("connect to selected PID %d: %w", t.PID, err)
	}
	if process != t.Process {
		client.close()
		return nil, fmt.Errorf("%w: process %d has changed", ErrDisconnected, t.PID)
	}
	return client, nil
}

func sessionForPID(ctx context.Context, pid int) (*session, Target, error) {
	candidates, err := endpoints()
	if err != nil {
		return nil, Target{}, err
	}
	for _, ep := range candidates {
		if ep.pid != pid {
			continue
		}
		client, process, err := openSession(ctx, ep)
		if err != nil {
			continue
		}
		return client, Target{Process: process, ep: ep}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, Target{}, err
	}
	return nil, Target{}, fmt.Errorf("no live Go Remote endpoint for PID %d", pid)
}

func openSession(ctx context.Context, ep endpoint) (*session, Process, error) {
	dialer := net.Dialer{Timeout: ioTimeout}
	conn, err := dialer.DialContext(ctx, "unix", ep.path)
	if err != nil {
		return nil, Process{}, err
	}
	client := &session{
		ctx:  ctx,
		conn: conn,
		stop: context.AfterFunc(ctx, func() { conn.Close() }),
	}
	pid, err := sameUserPID(conn.(*net.UnixConn))
	if err != nil || pid != ep.pid {
		client.close()
		return nil, Process{}, errPeerMismatch
	}
	hello, err := client.exchange(request{Version: version, Op: "hello"})
	if err != nil {
		client.close()
		return nil, Process{}, err
	}
	if hello.Process == nil || hello.Process.PID != pid || hello.Process.Name == "" {
		client.close()
		return nil, Process{}, errors.New("invalid hello response")
	}
	return client, *hello.Process, nil
}

func (s *session) close() {
	s.stop()
	s.conn.Close()
}

func (s *session) exchange(req request) (response, error) {
	var reply response
	if err := s.conn.SetDeadline(s.deadline(ioTimeout)); err != nil {
		return reply, err
	}
	if err := writeFrame(s.conn, maxRequest, req); err != nil {
		return reply, err
	}
	if req.Op == "call" {
		if err := s.conn.SetReadDeadline(s.deadline(callTimeout + ioTimeout)); err != nil {
			return reply, err
		}
	}
	if err := readFrame(s.conn, maxResponse, &reply); err != nil {
		return reply, err
	}
	if reply.Version != version {
		return reply, errors.New("unsupported protocol version")
	}
	if reply.Error != "" {
		if req.Op == "call" && reply.ErrorKind == "application" {
			return reply, &ApplicationError{Message: reply.Error}
		}
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

func (s *session) deadline(duration time.Duration) time.Time {
	deadline := time.Now().Add(duration)
	if limit, ok := s.ctx.Deadline(); ok && limit.Before(deadline) {
		return limit
	}
	return deadline
}

func (s *session) call(symbol string, args json.RawMessage, cancelOnDisconnect bool) (json.RawMessage, error) {
	reply, err := s.exchange(request{
		Version: version, Op: "call", Symbol: symbol, Args: args, CancelOnDisconnect: cancelOnDisconnect,
	})
	if err != nil {
		return nil, err
	}
	if result := bytes.TrimSpace(reply.Results); len(result) == 0 || result[0] != '[' {
		return nil, errors.New("invalid call results")
	}
	return reply.Results, nil
}

func (s *session) catalog() ([]registry.Symbol, error) {
	return fetchCatalog[registry.Symbol](s, false)
}

func fetchCatalog[T any](s *session, includeCall bool) ([]T, error) {
	symbols := []T{}
	for {
		offset := len(symbols)
		reply, err := s.exchange(request{Version: version, Op: "symbols", Offset: offset, IncludeCall: includeCall})
		if err != nil {
			return nil, err
		}
		if reply.Symbols == nil || (reply.Next != nil && (len(reply.Symbols) == 0 || *reply.Next != offset+len(reply.Symbols))) {
			return nil, errors.New("invalid symbol page")
		}
		for _, raw := range reply.Symbols {
			var symbol T
			if err := json.Unmarshal(raw, &symbol); err != nil {
				return nil, fmt.Errorf("decode symbol: %w", err)
			}
			symbols = append(symbols, symbol)
		}
		if reply.Next == nil {
			return symbols, nil
		}
	}
}

// Invoke returns typed-call results even when the application returned an error.
func (t Target) Invoke(ctx context.Context, symbol string, args json.RawMessage) (json.RawMessage, error) {
	client, err := t.open(ctx)
	if err != nil {
		return nil, err
	}
	defer client.close()
	reply, err := client.exchange(request{Version: version, Op: "call", Symbol: symbol, Args: args, Typed: true})
	var appErr *ApplicationError
	if errors.As(err, &appErr) {
		if len(reply.Results) == 0 {
			return nil, errors.New("upgrade the attached Go Remote listener to use typed calls")
		}
		return reply.Results, &ApplicationError{Message: reply.ApplicationMessage}
	}
	if err == nil {
		if raw := bytes.TrimSpace(reply.Results); len(raw) == 0 || raw[0] != '[' {
			return nil, errors.New("invalid call results")
		}
	}
	return reply.Results, targetExchangeError(ctx, err)
}
