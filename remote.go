// Package goremote is the application-side library for Go Remote, a developer
// console for discovering and interacting with running Go applications.
package goremote

import (
	"errors"
	"slices"
	"sync"

	"goremote/internal/transport"
)

var listenerState struct {
	sync.Mutex
	active bool
}

// Server is the application's local Go Remote listener. Use Close on shutdown.
type Server struct {
	listener *transport.Server
	once     sync.Once
	closeErr error
}

type startOptions struct {
	allExports bool
	readOnly   []string
}

// Option configures the Go Remote listener.
type Option func(*startOptions)

// WithAllExportedCalls enables calls to every supported exported function in
// the compiled catalog. These functions can change application state.
func WithAllExportedCalls() Option {
	return func(opts *startOptions) { opts.allExports = true }
}

// WithReadOnlyCalls enables the named functions that the application declares
// read-only. Names use the full import path followed by a dot and function name.
func WithReadOnlyCalls(names ...string) Option {
	names = slices.Clone(names)
	return func(opts *startOptions) {
		if opts.readOnly == nil {
			opts.readOnly = []string{}
		}
		opts.readOnly = append(opts.readOnly, names...)
	}
}

// Start publishes the application's symbol catalog on a private Linux socket.
// Call it from main after the generated registry has initialized.
func Start(options ...Option) (*Server, error) {
	listenerState.Lock()
	defer listenerState.Unlock()
	if listenerState.active {
		return nil, errors.New("Go Remote is already running in this process")
	}
	var opts startOptions
	for _, option := range options {
		if option == nil {
			return nil, errors.New("nil Go Remote option")
		}
		option(&opts)
	}
	listener, err := transport.Listen(opts.allExports, opts.readOnly)
	if err != nil {
		return nil, err
	}
	listenerState.active = true
	return &Server{listener: listener}, nil
}

// Close stops the listener and its sessions and removes its socket.
func (s *Server) Close() error {
	s.once.Do(func() {
		if s.listener == nil {
			return
		}
		s.closeErr = s.listener.Close()
		listenerState.Lock()
		listenerState.active = false
		listenerState.Unlock()
	})
	return s.closeErr
}
