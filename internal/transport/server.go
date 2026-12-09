package transport

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"goremote/registry"
)

// Server serves the catalog and opted-in calls over a Unix listener.
type Server struct {
	listener *net.UnixListener
	process  Process
	calls    *invoker
	workers  sync.WaitGroup
	mu       sync.Mutex
	closed   bool
	clients  map[*net.UnixConn]struct{}
}

// Listen creates a private socket and starts accepting sessions.
func Listen(allExports bool, readOnly []string) (_ *Server, err error) {
	var calls *invoker
	if allExports || len(readOnly) > 0 {
		calls, err = prepareCalls(allExports, readOnly, registry.Symbols())
		if err != nil {
			return nil, err
		}
	}
	defer func() {
		if err != nil && calls != nil {
			calls.cancel()
		}
	}()
	dir, err := socketDirectory(true)
	if err != nil {
		return nil, err
	}
	var nonce [8]byte
	rand.Read(nonce[:])
	path := filepath.Join(dir, fmt.Sprintf("%d-%x.sock", os.Getpid(), nonce))
	if len(path) > 107 {
		return nil, fmt.Errorf("Unix socket path %q exceeds 107 bytes", path)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		return nil, fmt.Errorf("set socket permissions: %w", err)
	}
	name, err := os.Executable()
	if err != nil {
		name = os.Args[0]
	}
	server := &Server{
		listener: listener,
		process:  Process{PID: os.Getpid(), Name: filepath.Base(name)},
		calls:    calls,
		clients:  make(map[*net.UnixConn]struct{}),
	}
	server.workers.Go(server.accept)
	return server, nil
}

func (s *Server) accept() {
	defer s.listener.Close()
	for {
		conn, err := s.listener.AcceptUnix()
		if err != nil {
			return
		}
		if _, err := sameUserPID(conn); err != nil {
			conn.Close()
			continue
		}
		s.mu.Lock()
		if s.closed || len(s.clients) >= maxSessions {
			s.mu.Unlock()
			conn.Close()
			continue
		}
		s.clients[conn] = struct{}{}
		s.workers.Go(func() {
			defer func() {
				conn.Close()
				s.mu.Lock()
				delete(s.clients, conn)
				s.mu.Unlock()
			}()
			s.serve(conn)
		})
		s.mu.Unlock()
	}
}

// Close closes the listener and waits for its workers to exit.
func (s *Server) Close() error {
	if s.calls != nil {
		s.calls.cancel()
	}
	s.mu.Lock()
	s.closed = true
	err := s.listener.Close()
	for conn := range s.clients {
		conn.Close()
	}
	s.mu.Unlock()
	s.workers.Wait()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (s *Server) serve(conn net.Conn) {
	var snapshot []registry.Symbol
	for {
		if err := conn.SetDeadline(time.Now().Add(ioTimeout)); err != nil {
			return
		}
		var req request
		if err := readFrame(conn, maxRequest, &req); err != nil {
			return
		}
		reply := response{Version: version}
		switch {
		case req.Version != version:
			reply.Error = "unsupported protocol version"
		case req.Op == "hello":
			reply.Process = &s.process
		case req.Op == "signature":
			reply = s.calls.signature(req)
		case req.Op == "call":
			if req.Typed || req.CancelOnDisconnect {
				s.singleCall(conn, req)
				return
			}
			reply = s.calls.invoke(req, context.Background())
			if err := conn.SetWriteDeadline(time.Now().Add(ioTimeout)); err != nil {
				return
			}
		case req.Op == "symbols":
			if snapshot == nil {
				snapshot = registry.Symbols()
				if snapshot == nil {
					snapshot = []registry.Symbol{}
				}
				slices.SortFunc(snapshot, func(a, b registry.Symbol) int {
					return cmp.Or(cmp.Compare(a.PackagePath, b.PackagePath), cmp.Compare(a.Owner, b.Owner),
						cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
				})
			}
			var calls *invoker
			if req.IncludeCall {
				calls = s.calls
			}
			reply = symbolPage(snapshot, req.Offset, calls)
		default:
			reply.Error = "unsupported operation"
		}
		err := writeFrame(conn, maxResponse, reply)
		if errors.Is(err, errFrameTooLarge) {
			err = writeFrame(conn, maxResponse, callFailure(req.Op+" response exceeds size limit"))
		}
		if err != nil {
			return
		}
	}
}

func symbolPage(symbols []registry.Symbol, offset int, calls *invoker) response {
	reply := response{Version: version}
	if offset < 0 || offset > len(symbols) {
		reply.Error = "invalid symbol offset"
		return reply
	}
	reply.Symbols = []json.RawMessage{}
	empty, _ := json.Marshal(reply)
	end := len(symbols)
	reply.Next = &end
	withNext, _ := json.Marshal(reply)
	nextSize := len(withNext) - len(empty)
	size := len(empty)
	for i := offset; i < end; i++ {
		symbol := symbols[i]
		var entry any = symbol
		if calls != nil && symbol.Bindable && symbol.Kind == "function" && symbol.Owner == "" {
			if target, ok := calls.targets[symbol.PackagePath+"."+symbol.Name]; ok {
				info := CallInfo{Results: target.fn.Type().NumOut(), HasError: target.hasError}
				if info.HasError {
					info.Results--
				}
				entry = CatalogEntry{Symbol: symbol, Call: &info}
			}
		}
		row, err := json.Marshal(entry)
		if err != nil {
			return response{Version: version, Error: "could not encode symbol"}
		}
		rowSize := len(row)
		if len(reply.Symbols) > 0 {
			rowSize++ // comma between entries
		}
		overhead := nextSize
		if i+1 == end {
			overhead = 0
		}
		if size+rowSize+overhead > maxResponse {
			if len(reply.Symbols) == 0 {
				return response{Version: version, Error: "symbol exceeds response size limit"}
			}
			next := i
			reply.Next = &next
			return reply
		}
		reply.Symbols = append(reply.Symbols, row)
		size += rowSize
	}
	reply.Next = nil
	return reply
}

// A one-shot invocation owns this connection. Closing it cancels a cooperative call.
func (s *Server) singleCall(conn net.Conn, req request) {
	if conn.SetReadDeadline(time.Time{}) != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		var b [1]byte
		_, _ = conn.Read(b[:])
		cancel()
	}()
	reply := s.calls.invoke(req, ctx)
	if conn.SetWriteDeadline(time.Now().Add(ioTimeout)) != nil {
		return
	}
	if errors.Is(writeFrame(conn, maxResponse, reply), errFrameTooLarge) {
		_ = writeFrame(conn, maxResponse, callFailure("call response exceeds size limit"))
	}
}
