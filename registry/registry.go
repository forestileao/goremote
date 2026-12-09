// Package registry stores symbol metadata and function references registered by
// generated Go Remote code in the application.
package registry

import (
	"slices"
	"sync"
)

// Symbol describes an exported Go declaration. Bindable marks a declaration
// that can have a native reference. Function holds that reference at runtime.
type Symbol struct {
	PackagePath string `json:"package_path"`
	Owner       string `json:"owner,omitempty"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Type        string `json:"type"`
	Value       string `json:"value,omitempty"`
	ConstBase   string `json:"const_base,omitempty"`
	Bindable    bool   `json:"bindable,omitempty"`
	Function    any    `json:"-"`
}

var (
	mu      sync.Mutex
	symbols []Symbol
)

// Register adds declarations from a generated package initializer.
func Register(entries []Symbol) {
	mu.Lock()
	defer mu.Unlock()
	symbols = append(symbols, entries...)
}

// Symbols returns a snapshot of the registered declarations.
func Symbols() []Symbol {
	mu.Lock()
	defer mu.Unlock()
	return slices.Clone(symbols)
}
