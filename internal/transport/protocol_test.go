package transport

import (
	"encoding/binary"
	"errors"
	"fmt"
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
	symbols := []registry.Symbol{}
	for _, name := range []string{"A", "B", "C"} {
		symbols = append(symbols, registry.Symbol{
			PackagePath: "example.test/fixture", Name: name, Kind: "constant",
			Type: "string", Value: strings.Repeat("<", 60000),
		})
	}
	firstFunction := len(symbols)
	const packages, functionsPerPackage, typesPerPackage = 160, 6, 144
	for p := range packages {
		path := fmt.Sprintf("example.test/fixture/pkg%03d", p)
		for f := range functionsPerPackage {
			result := p*functionsPerPackage + f
			symbols = append(symbols, registry.Symbol{
				PackagePath: path, Name: fmt.Sprintf("Func%02d", f), Kind: "function",
				Type: "func() int", Bindable: true, Function: func() int { return result },
			})
		}
		for n := range typesPerPackage {
			symbols = append(symbols, registry.Symbol{
				PackagePath: path, Name: fmt.Sprintf("Model%03d", n), Kind: "type",
				Type: "struct{ ID int64; ParentID int64; State string; Labels map[string]string; Children []int64 }",
			})
		}
	}
	registerFixture.Do(func() {
		unsorted := slices.Clone(symbols)
		slices.Reverse(unsorted)
		registry.Register(unsorted)
	})
	want := slices.Clone(symbols)
	for i := range want {
		want[i].Function = nil
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	symbols[firstFunction].Function = func() int {
		close(started)
		<-release
		return 0
	}
	calls := newTestInvoker(t, true, nil, symbols)
	if got := len(calls.targets); got != packages*functionsPerPackage {
		t.Fatalf("indexed %d functions, want %d", got, packages*functionsPerPackage)
	}
	server := &Server{process: process, calls: calls}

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
	if _, err := client.exchange(request{Version: version, Op: "unknown"}); err == nil || err.Error() != "unsupported operation" {
		t.Fatalf("unexpected response to unsupported operation: %v", err)
	}
	hello, err := client.exchange(request{Version: version, Op: "hello"})
	if err != nil || hello.Process == nil || *hello.Process != process {
		t.Fatalf("hello: %+v, %v", hello.Process, err)
	}
	viewer := pipeSession(t, server)
	t.Cleanup(unblock)
	callResult := make(chan error, 1)
	go func() {
		result, err := client.call("example.test/fixture/pkg000.Func00", []byte("[]"), false)
		if err == nil && string(result) != "[0]" {
			err = fmt.Errorf("first package returned %s, want [0]", result)
		}
		callResult <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("fixture function did not start")
	}

	first, err := viewer.exchange(request{Version: version, Op: "symbols"})
	if err != nil || first.Next == nil || *first.Next != 2 || len(first.Symbols) != 2 {
		t.Fatalf("first page should contain two symbols and a next offset: got %d symbols, %v", len(first.Symbols), err)
	}
	got, err := viewer.catalog()
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("catalog should contain the entire sorted snapshot: got %d symbols, want %d, %v", len(got), len(want), err)
	}
	shellView, err := fetchCatalog[CatalogEntry](viewer, true)
	if err != nil || len(shellView) != len(want) {
		t.Fatalf("shell catalog: got %d entries, %v", len(shellView), err)
	}
	var granted int
	for _, entry := range shellView {
		if entry.Call != nil {
			if !entry.Bindable || entry.Call.Results != 1 || entry.Call.HasError {
				t.Fatalf("incorrect call metadata for %s.%s: %+v", entry.PackagePath, entry.Name, entry.Call)
			}
			granted++
		}
	}
	if granted != packages*functionsPerPackage {
		t.Fatalf("shell advertised %d callable functions", granted)
	}
	second := "example.test/fixture/pkg080.Func00"
	if _, err := viewer.call(second, []byte("[]"), false); err == nil || err.Error() != "busy" {
		t.Fatalf("second session should see the occupied slot: %v", err)
	}
	unblock()
	if err := <-callResult; err != nil {
		t.Fatal(err)
	}
	for target, expected := range map[string]string{
		second:                               "[480]",
		"example.test/fixture/pkg159.Func00": "[954]",
	} {
		result, err := viewer.call(target, []byte("[]"), false)
		if err != nil || string(result) != expected {
			t.Fatalf("%s returned %s, %v, want %s", target, result, err, expected)
		}
	}
}

func TestSymbolTooLargeForPage(t *testing.T) {
	reply := symbolPage([]registry.Symbol{{Value: strings.Repeat("x", maxResponse)}}, 0, nil)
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
