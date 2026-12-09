package transport

import (
	"context"
	"errors"
	"net"
	"testing"
)

func TestPinnedCallConnectionLoss(t *testing.T) {
	conn, peer := net.Pipe()
	defer conn.Close()
	peer.Close()
	client := session{ctx: t.Context(), conn: conn}
	_, err := client.call("example.test/app.Count", []byte("[]"), false)
	if got := targetExchangeError(t.Context(), err); !errors.Is(got, ErrDisconnected) {
		t.Fatalf("broken call connection returned %v, want a disconnect", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := targetExchangeError(ctx, err); !errors.Is(got, context.Canceled) || errors.Is(got, ErrDisconnected) {
		t.Fatalf("canceled call returned %v, want cancellation", got)
	}
}
