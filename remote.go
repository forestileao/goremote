// Package goremote is the application-side library for Go Remote, a developer
// console for discovering and interacting with running Go applications.
package goremote

import (
	"errors"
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

// Start publishes the application's symbol catalog on a private Linux socket.
// Call it from main after the generated registry has initialized.
func Start() (*Server, error) {
	listenerState.Lock()
	defer listenerState.Unlock()
	if listenerState.active {
		return nil, errors.New("Go Remote is already running in this process")
	}
	listener, err := transport.Listen()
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
