package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"goremote/registry"
)

type session struct {
	ctx  context.Context
	conn net.Conn
	stop func() bool
}

// Processes lists live same-user Go Remote endpoints, ordered by PID.
func Processes(ctx context.Context) ([]Process, error) {
	candidates, err := endpoints()
	if err != nil {
		return nil, err
	}
	var processes []Process
	for _, ep := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(processes) > 0 && processes[len(processes)-1].PID == ep.pid {
			continue
		}
		probe, cancel := context.WithTimeout(ctx, probeTimeout)
		client, process, err := openSession(probe, ep)
		if err == nil {
			client.close()
			processes = append(processes, process)
		}
		cancel()
	}
	return processes, ctx.Err()
}

// Catalog fetches and validates all pages from a single live process.
func Catalog(ctx context.Context, pid int) ([]registry.Symbol, error) {
	client, err := sessionForPID(ctx, pid)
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
	client, err := sessionForPID(ctx, pid)
	if err != nil {
		return nil, err
	}
	defer client.close()
	return client.call(symbol, args)
}

func sessionForPID(ctx context.Context, pid int) (*session, error) {
	candidates, err := endpoints()
	if err != nil {
		return nil, err
	}
	for _, ep := range candidates {
		if ep.pid != pid {
			continue
		}
		client, _, err := openSession(ctx, ep)
		if err != nil {
			continue
		}
		return client, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("no live Go Remote endpoint for PID %d", pid)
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
		return nil, Process{}, errors.New("socket peer does not match its endpoint")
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

func (s *session) call(symbol string, args json.RawMessage) (json.RawMessage, error) {
	reply, err := s.exchange(request{Version: version, Op: "call", Symbol: symbol, Args: args})
	if err != nil {
		return nil, err
	}
	if result := bytes.TrimSpace(reply.Results); len(result) == 0 || result[0] != '[' {
		return nil, errors.New("invalid call results")
	}
	return reply.Results, nil
}

func (s *session) catalog() ([]registry.Symbol, error) {
	symbols := []registry.Symbol{}
	for {
		offset := len(symbols)
		reply, err := s.exchange(request{Version: version, Op: "symbols", Offset: offset})
		if err != nil {
			return nil, err
		}
		if reply.Symbols == nil || (reply.Next != nil && (len(reply.Symbols) == 0 || *reply.Next != offset+len(reply.Symbols))) {
			return nil, errors.New("invalid symbol page")
		}
		for _, raw := range reply.Symbols {
			var symbol registry.Symbol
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
