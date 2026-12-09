package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func benchmarkAdd(a, b int64) int64 { return a + b }

func BenchmarkCallAdapter(b *testing.B) {
	const payload = "[9007199254740993,2]"
	target, ok := prepareTarget(benchmarkAdd)
	if !ok {
		b.Fatal("unsupported benchmark target")
	}
	b.Run("reflection", func(b *testing.B) {
		args := json.RawMessage(payload)
		ctx := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			result := target.execute(ctx, args, false)
			if result.Error != "" || string(result.Results) != "[9007199254740995]" {
				b.Fatalf("unexpected result: %+v", result)
			}
		}
	})
	b.Run("typed", func(b *testing.B) {
		args := json.RawMessage(payload)
		b.ReportAllocs()
		for b.Loop() {
			var raw []json.RawMessage
			if err := json.Unmarshal(args, &raw); err != nil || len(raw) != 2 {
				b.Fatalf("invalid arguments: %v", err)
			}
			var left, right int64
			if err := json.Unmarshal(raw[0], &left); err != nil {
				b.Fatal(err)
			}
			if err := json.Unmarshal(raw[1], &right); err != nil {
				b.Fatal(err)
			}
			body, err := json.Marshal([]any{benchmarkAdd(left, right)})
			if err != nil || string(body) != "[9007199254740995]" {
				b.Fatalf("unexpected result: %s, %v", body, err)
			}
		}
	})
}

func BenchmarkCallRoundTrip(b *testing.B) {
	calls, err := prepareCalls(true, nil, functionSymbols(map[string]any{"Add": benchmarkAdd}))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(calls.cancel)
	server := &Server{calls: calls}
	b.Run("pipe", func(b *testing.B) {
		client, peer := net.Pipe()
		benchmarkCallExchange(b, server, client, peer)
	})
	b.Run("unix", func(b *testing.B) {
		dir, err := os.MkdirTemp("/tmp", "gr-bench-")
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { os.RemoveAll(dir) })
		addr := &net.UnixAddr{Name: filepath.Join(dir, "call.sock"), Net: "unix"}
		listener, err := net.ListenUnix("unix", addr)
		if errors.Is(err, syscall.EPERM) {
			b.Skipf("environment prohibits Unix listeners: %v", err)
		}
		if err != nil {
			b.Fatal(err)
		}
		defer listener.Close()
		client, err := net.DialUnix("unix", nil, addr)
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { client.Close() })
		peer, err := listener.AcceptUnix()
		if err != nil {
			b.Fatal(err)
		}
		benchmarkCallExchange(b, server, client, peer)
	})
}

func benchmarkCallExchange(b *testing.B, server *Server, conn, peer net.Conn) {
	b.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer peer.Close()
		server.serve(peer)
	}()
	b.Cleanup(func() {
		conn.Close()
		<-done
	})
	client := session{conn: conn, ctx: b.Context()}
	args := json.RawMessage("[9007199254740993,2]")
	b.ReportAllocs()
	for b.Loop() {
		result, err := client.call(fixturePackage+".Add", args, false)
		if err != nil || string(result) != "[9007199254740995]" {
			b.Fatalf("unexpected result: %s, %v", result, err)
		}
	}
}

func BenchmarkCallIndex(b *testing.B) {
	functions := make(map[string]any, 1000)
	for i := range 1000 {
		functions[fmt.Sprintf("Add%d", i)] = benchmarkAdd
	}
	symbols := functionSymbols(functions)
	b.ReportAllocs()
	for b.Loop() {
		calls, err := prepareCalls(true, nil, symbols)
		if err != nil || len(calls.targets) != len(functions) {
			b.Fatalf("unexpected call index: %v", err)
		}
		calls.cancel()
	}
}
