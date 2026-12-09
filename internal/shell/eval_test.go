package shell

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"goremote/internal/transport"
	"goremote/registry"
)

const usersPath = "example.test/app/users"

func testCatalog() []transport.CatalogEntry {
	function := func(path, name string, info *transport.CallInfo) transport.CatalogEntry {
		return transport.CatalogEntry{
			Symbol: registry.Symbol{PackagePath: path, Name: name, Kind: "function", Type: "func(id int64)", Bindable: true},
			Call:   info,
		}
	}
	return []transport.CatalogEntry{
		function(usersPath, "FindByID", &transport.CallInfo{Results: 1, HasError: true}),
		function(usersPath, "FindAll", &transport.CallInfo{Results: 1}),
		function(usersPath, "FindHidden", nil),
		function(usersPath, "Echo", &transport.CallInfo{Results: 1}),
		function(usersPath, "Greet", &transport.CallInfo{Results: 1}),
		function("example.test/other/users", "FindAgain", &transport.CallInfo{Results: 1}),
		{Symbol: registry.Symbol{PackagePath: usersPath, Name: "DefaultName", Kind: "constant", Type: "string", Value: `"Pedro"`}},
		{Symbol: registry.Symbol{PackagePath: usersPath, Name: "ActiveUser", Kind: "variable", Type: "*User"}},
		{Symbol: registry.Symbol{PackagePath: usersPath, Name: "User", Kind: "type", Type: "struct"}},
		{Symbol: registry.Symbol{PackagePath: usersPath, Owner: "User", Name: "Name", Kind: "field", Type: "string"}},
		{Symbol: registry.Symbol{PackagePath: usersPath, Owner: "User", Name: "Display", Kind: "method", Type: "func() string"}},
	}
}

func TestShellCompletionIsLocal(t *testing.T) {
	entries := testCatalog()
	for i := range 24003 - len(entries) {
		entries = append(entries, transport.CatalogEntry{Symbol: registry.Symbol{
			PackagePath: fmt.Sprintf("example.test/pkg%03d", i/150), Kind: "type", Name: fmt.Sprintf("Model%03d", i%150),
		}})
	}
	e := newCatalog(entries)
	for _, test := range []struct {
		line string
		want []string
	}{
		{"user", []string{"s.", "s_2."}},
		{"users.Fi", []string{"ndAll(", "ndByID("}},
		{"users_2.Fi", []string{"ndAgain("}},
		{"h(users.FindB", []string{"yID"}},
		{"h(users.User.", []string{"Display", "Name"}},
		{"users.FindByID(tr", []string{"ue"}},
		{"users.Echo(users.Def", []string{"aultName"}},
		{`json("users.Fi`, nil},
		{"// users.Fi", nil},
	} {
		runes := []rune(test.line)
		matches, _ := e.Do(runes, len(runes))
		var got []string
		for _, match := range matches {
			got = append(got, string(match.suffix))
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%q: got %v, want %v", test.line, got, test.want)
		}
	}
	for _, test := range []struct{ line, want string }{
		{"packages()", "users_2\texample.test/other/users"},
		{`symbols("users")`, "FindHidden  func(id int64)  [unavailable]"},
		{"h(users.FindByID)", "[callable]"},
		{"h(users.User.Display)", "User.Display  func() string"},
	} {
		result, _, err := e.catalogCommand(test.line)
		if err != nil || !strings.Contains(result, test.want) {
			t.Errorf("%s: missing %q, %v", test.line, test.want, err)
		}
	}

	for i := range entries {
		entries[i].Call = nil
	}
	discovery := newCatalog(entries)
	line := []rune("users.")
	if matches, _ := discovery.Do(line, len(line)); len(matches) != 3 {
		t.Fatalf("discovery-only package should offer its constant, type and variable: %+v", matches)
	} else {
		for _, match := range matches {
			if strings.HasSuffix(string(match.suffix), "(") {
				t.Fatalf("discovery-only package offered a call: %q", match.suffix)
			}
		}
	}
	result, _, err := discovery.catalogCommand("h(users.FindByID)")
	if err != nil || !strings.Contains(result, "[unavailable]") {
		t.Fatalf("discovery-only help: %q, %v", result, err)
	}
}
