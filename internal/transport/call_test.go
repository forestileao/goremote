package transport

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"goremote/registry"
)

const fixturePackage = "example.test/fixture"

func TestCallPoliciesAndResults(t *testing.T) {
	var sideEffects atomic.Int32
	type detail struct {
		IDs map[string][1]int64
	}
	symbols := functionSymbols(map[string]any{
		"Add":         func(a, b int64) int64 { return a + b },
		"Denied":      func() { sideEffects.Add(1) },
		"Err":         func() (int, error) { return 1, errors.New("fixture error") },
		"Panic":       func() { panic("private panic value") },
		"Echo":        func(value *detail) *detail { return value },
		"Unsupported": func(arguments ...int) {},
		"Custom":      func(value time.Time) {},
		"Large":       func() string { return strings.Repeat("x", maxResponse-4) },
	})

	disabled := pipeSession(t, &Server{})
	expectCallError(t, disabled, "Add", "[1,2]", "calls are disabled")
	t.Run("allowlist rejects configuration errors", func(t *testing.T) {
		for _, name := range []string{"Missing", "Unsupported", "Custom"} {
			if _, err := prepareCalls(false, []string{fixturePackage + "." + name}, symbols); err == nil {
				t.Fatalf("accepted %s", name)
			}
		}
		if _, err := prepareCalls(true, []string{}, symbols); err == nil {
			t.Fatal("accepted conflicting call options")
		}
	})
	t.Run("allowlist checks permission and concrete argument types", func(t *testing.T) {
		list := []string{"Add", "Err", "Panic", "Echo", "Large"}
		for n := range list {
			list[n] = fixturePackage + "." + list[n]
		}
		client := callSession(t, newTestInvoker(t, false, list, symbols))
		expectCallError(t, client, "Denied", `{"invalid":"array"}`, "not allowed")
		if sideEffects.Load() != 0 {
			t.Fatal("denied function ran")
		}
		expectCallError(t, client, "Add", "[1]", "expected 2 arguments")
		expectCallError(t, client, "Add", "[null,2]", "cannot be null")
		expectCallError(t, client, "Add", `[1.5,2]`, "does not match type")
		if _, err := client.call(fixturePackage+".Panic", []byte("[]"), false); err == nil || err.Error() != "function panicked" {
			t.Fatalf("panic response exposed details or did not fail: %v", err)
		}
		_, err := client.call(fixturePackage+".Err", []byte("[]"), false)
		var appErr *ApplicationError
		if !errors.As(err, &appErr) || !strings.Contains(appErr.Message, "fixture error") {
			t.Fatalf("expected an application error, got %v", err)
		}
		expectCallError(t, client, "Large", "[]", "response exceeds size limit")
		expectCallResult(t, client, "Add", "[9007199254740993,2]", "[9007199254740995]")
		expectCallResult(t, client, "Echo", `[{"IDs":{"k":[7]}}]`, `[{"IDs":{"k":[7]}}]`)
	})
	t.Run("all exports includes only supported functions", func(t *testing.T) {
		client := callSession(t, newTestInvoker(t, true, nil, symbols))
		expectCallResult(t, client, "Denied", "[]", "[]")
		if sideEffects.Load() != 1 {
			t.Fatal("enabled function did not run")
		}
		expectCallError(t, client, "Unsupported", "[]", "not allowed or supported")
		expectCallError(t, client, "Custom", "[]", "not allowed or supported")
	})
}

func TestCallRejectsAllocationAmplification(t *testing.T) {
	var calls atomic.Int32
	symbols := functionSymbols(map[string]any{
		"Fixed":  func(*[8 << 20]byte) { calls.Add(1) },
		"Nested": func([]*[512 << 10]byte) { calls.Add(1) },
		"Large": func() []string {
			part := strings.Repeat("x", 64<<10)
			values := make([]string, 32)
			for i := range values {
				values[i] = part
			}
			return values
		},
	})
	if _, err := prepareCalls(false, []string{fixturePackage + ".Fixed"}, symbols); err == nil {
		t.Fatal("accepted a fixed argument larger than the decode budget")
	}
	client := callSession(t, newTestInvoker(t, true, nil, symbols))
	expectCallError(t, client, "Nested", "[[[],[],[]]]", "decode memory budget")
	if calls.Load() != 0 {
		t.Fatal("oversized arguments reached the native call")
	}
	expectCallError(t, client, "Large", "[]", "response exceeds size limit")
}

func TestCallCancellationAndProcessSlot(t *testing.T) {
	t.Run("cooperative timeout and shutdown", func(t *testing.T) {
		entered := make(chan struct{}, 1)
		observed := make(chan error, 1)
		symbols := functionSymbols(map[string]any{
			"Wait": func(ctx context.Context) error {
				entered <- struct{}{}
				<-ctx.Done()
				observed <- ctx.Err()
				return ctx.Err()
			},
			"Count": func() int { return 42 },
		})
		for _, scenario := range []struct {
			end      error
			response string
		}{
			{context.DeadlineExceeded, "call timed out"},
			{context.Canceled, "call canceled"},
		} {
			t.Run(scenario.response, func(t *testing.T) {
				inv := newTestInvoker(t, true, nil, symbols)
				if scenario.end == context.DeadlineExceeded {
					inv.timeout = 100 * time.Millisecond
				}
				client := callSession(t, inv)
				reply := make(chan error, 1)
				go func() {
					_, err := client.call(fixturePackage+".Wait", []byte("[]"), false)
					reply <- err
				}()
				select {
				case <-entered:
				case <-time.After(2 * time.Second):
					t.Fatal("function never started")
				}
				if scenario.end == context.Canceled {
					inv.cancel()
				}
				select {
				case err := <-observed:
					if !errors.Is(err, scenario.end) {
						t.Fatalf("function observed %v, want %v", err, scenario.end)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("function never observed cancellation")
				}
				if err := <-reply; err == nil || err.Error() != scenario.response {
					t.Fatalf("call returned %v, want %s", err, scenario.response)
				}
				waitForSlot(t, callSession(t, newTestInvoker(t, true, nil, symbols)))
			})
		}
	})

	for _, mode := range []struct {
		name  string
		typed bool
	}{
		{"typed", true},
		{"one-shot", false},
	} {
		t.Run(mode.name+" disconnect cancels context and retains an active slot", func(t *testing.T) {
			started := make(chan struct{})
			canceled := make(chan struct{})
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			t.Cleanup(unblock)
			symbols := functionSymbols(map[string]any{
				"Block": func(ctx context.Context) {
					close(started)
					<-ctx.Done()
					close(canceled)
					<-release
				},
				"Count": func() int { return 42 },
			})
			inv := newTestInvoker(t, true, nil, symbols)
			client := callSession(t, inv)
			reply := make(chan error, 1)
			go func() {
				_, err := client.exchange(request{
					Version: version, Op: "call", Symbol: fixturePackage + ".Block",
					Args: []byte("[]"), Typed: mode.typed, CancelOnDisconnect: !mode.typed,
				})
				reply <- err
			}()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("call did not reach the application")
			}
			if err := client.conn.Close(); err != nil {
				t.Fatal(err)
			}
			if err := <-reply; err == nil {
				t.Fatal("closed client received a successful call result")
			}
			select {
			case <-canceled:
			case <-time.After(time.Second):
				t.Fatal("application did not observe the closed connection")
			}
			next := callSession(t, inv)
			expectCallError(t, next, "Count", "[]", "busy")
			unblock()
			waitForSlot(t, next)
		})
	}

	t.Run("non-cooperative call retains slot after timeout and restart", func(t *testing.T) {
		started := make(chan struct{})
		unblock := make(chan struct{})
		var once sync.Once
		release := func() { once.Do(func() { close(unblock) }) }
		t.Cleanup(release)
		symbols := functionSymbols(map[string]any{
			"Block": func() {
				close(started)
				<-unblock
			},
			"Count": func() int { return 42 },
		})
		first := newTestInvoker(t, true, nil, symbols)
		first.timeout = 100 * time.Millisecond
		client := callSession(t, first)
		expectCallError(t, client, "Block", "[]", "call timed out")
		select {
		case <-started:
		default:
			t.Fatal("function never started")
		}
		expectCallError(t, client, "Count", "[]", "busy")
		first.cancel()
		restarted := callSession(t, newTestInvoker(t, true, nil, symbols))
		expectCallError(t, restarted, "Count", "[]", "busy")
		release()
		waitForSlot(t, restarted)
	})
}

func functionSymbols(functions map[string]any) []registry.Symbol {
	symbols := make([]registry.Symbol, 0, len(functions))
	for name, fn := range functions {
		symbols = append(symbols, registry.Symbol{
			PackagePath: fixturePackage, Name: name, Kind: "function", Bindable: true, Function: fn,
		})
	}
	return symbols
}

func newTestInvoker(t *testing.T, all bool, allowed []string, symbols []registry.Symbol) *invoker {
	t.Helper()
	calls, err := prepareCalls(all, allowed, symbols)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(calls.cancel)
	return calls
}

func callSession(t *testing.T, calls *invoker) *session {
	t.Helper()
	return pipeSession(t, &Server{calls: calls})
}

func expectCallError(t *testing.T, client *session, name, args, want string) {
	t.Helper()
	if _, err := client.call(fixturePackage+"."+name, []byte(args), false); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: got %v, want %q", name, err, want)
	}
}

func expectCallResult(t *testing.T, client *session, name, args, want string) {
	t.Helper()
	got, err := client.call(fixturePackage+"."+name, []byte(args), false)
	if err != nil || string(got) != want {
		t.Fatalf("%s: got %s, %v, want %s", name, got, err, want)
	}
}

func waitForSlot(t *testing.T, client *session) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got, err := client.call(fixturePackage+".Count", []byte("[]"), false)
		if err == nil && string(got) == "[42]" {
			return
		}
		if err == nil || err.Error() != "busy" || time.Now().After(deadline) {
			t.Fatalf("slot not reusable: %s, %v", got, err)
		}
		time.Sleep(time.Millisecond)
	}
}
