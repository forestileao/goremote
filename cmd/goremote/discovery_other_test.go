//go:build !linux

package main

import (
	"testing"

	"goremote/registry"
)

func testLiveDiscovery(t *testing.T, _, _, _ string, _ []registry.Symbol) {
	t.Helper()
	t.Skip("live discovery requires Linux")
}
