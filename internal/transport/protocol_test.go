package transport

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"goremote/registry"
)

var registerFixture sync.Once

func TestCatalogExchange(t *testing.T) {
	process := Process{PID: 42, Name: "fixture"}
	server := &Server{process: process}
	want := []registry.Symbol{}
	for _, name := range []string{"A", "B", "C"} {
		want = append(want, registry.Symbol{
			PackagePath: "example.test/fixture", Name: name, Kind: "constant",
			Type: "string", Value: strings.Repeat("<", 60000),
		})
	}
	registerFixture.Do(func() {
		registry.Register([]registry.Symbol{want[2], want[1], want[0]})
	})

	oversized := pipeSession(t, server)
	if err := oversized.conn.SetDeadline(time.Now().Add(ioTimeout)); err != nil {
		t.Fatal(err)
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], maxRequest+1)
	if _, err := oversized.conn.Write(header[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := oversized.conn.Read(header[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("oversized request did not close connection: %v", err)
	}

	client := pipeSession(t, server)
	if _, err := client.exchange(request{Version: version, Op: "call"}); err == nil || err.Error() != "unsupported operation" {
		t.Fatalf("unexpected response to unsupported operation: %v", err)
	}
	hello, err := client.exchange(request{Version: version, Op: "hello"})
	if err != nil || hello.Process == nil || *hello.Process != process {
		t.Fatalf("hello: %+v, %v", hello.Process, err)
	}
	first, err := client.exchange(request{Version: version, Op: "symbols"})
	if err != nil || first.Next == nil || *first.Next != 2 || len(first.Symbols) != 2 {
		t.Fatalf("first page should contain two symbols and a next offset: got %d symbols, %v", len(first.Symbols), err)
	}
	got, err := client.catalog()
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("catalog should contain the entire sorted snapshot: got %d symbols, %v", len(got), err)
	}
}

func TestSymbolTooLargeForPage(t *testing.T) {
	reply := symbolPage([]registry.Symbol{{Value: strings.Repeat("x", maxResponse)}}, 0)
	if reply.Error != "symbol exceeds response size limit" || reply.Next != nil {
		t.Fatalf("oversized symbol must return an error without a retry offset: %+v", reply)
	}
}

func pipeSession(t *testing.T, server *Server) *session {
	t.Helper()
	client, peer := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer peer.Close()
		server.serve(peer)
	}()
	t.Cleanup(func() {
		client.Close()
		<-done
	})
	return &session{ctx: t.Context(), conn: client}
}
