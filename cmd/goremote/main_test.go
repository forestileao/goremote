package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"goremote/internal/testsupport"
	"goremote/registry"
)

func TestSymbolsAndBuild(t *testing.T) {
	dir := t.TempDir()
	cli := filepath.Join(dir, "goremote")
	testsupport.RunCLI(t, ".", "go", "build", "-o", cli, ".")
	app := filepath.Join(dir, "app")
	if err := os.CopyFS(app, os.DirFS("testdata/app")); err != nil {
		t.Fatal(err)
	}
	modulePath, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	testsupport.RunCLI(t, app, "go", "mod", "edit", "-replace=goremote="+modulePath)
	originalFiles := fixtureFiles(t, app)

	var catalog []registry.Symbol
	t.Run("catalog reflects the selected build", func(t *testing.T) {
		output := testsupport.RunCLI(t, app, cli, "symbols", "-tags", "goremote_fixture")
		if repeat := testsupport.RunCLI(t, app, cli, "symbols", "--tags=goremote_fixture"); !bytes.Equal(output, repeat) {
			t.Fatalf("catalog changed between runs:\n%s\n%s", output, repeat)
		}
		catalog = decodeCatalog(t, output)
		const appPrefix = "example.test/app."
		var identities []string
		for _, symbol := range catalog {
			name := symbol.Name
			if symbol.Owner != "" {
				name = symbol.Owner + "." + name
			}
			identities = append(identities, fmt.Sprintf("%s.%s:%s:%t", symbol.PackagePath, name, symbol.Kind, symbol.Bindable))
			if symbol.Type == "" {
				t.Errorf("missing type for %s", name)
			}
			if symbol.Name == "Large" && symbol.Value != "1267650600228229401496703205376" {
				t.Errorf("large constant lost precision: %q", symbol.Value)
			}
		}
		want := []string{
			appPrefix + "Alias:alias:false",
			appPrefix + "AccessValue:constant:false",
			appPrefix + "ByteValue:constant:false",
			appPrefix + "Half:constant:false",
			appPrefix + "Large:constant:false",
			appPrefix + "Count:function:true",
			appPrefix + "FindUser:function:true",
			appPrefix + "Identity:function:false",
			appPrefix + "Increment:function:true",
			appPrefix + "InvocationCount:function:true",
			appPrefix + "PanicCall:function:true",
			appPrefix + "PreviewProfile:function:true",
			appPrefix + "Tagged:function:true",
			appPrefix + "Access:type:false",
			appPrefix + "Profile:type:false",
			appPrefix + "Reader:type:false",
			appPrefix + "User:type:false",
			appPrefix + "Current:variable:false",
			appPrefix + "Profile.User:field:false",
			appPrefix + "Reader.Read:method:false",
			appPrefix + "User.Name:field:false",
			appPrefix + "User.Display:method:false",
			"example.test/app/bridge/internal/detail.Detail:function:true",
		}
		if !slices.Equal(identities, want) {
			t.Fatalf("catalog identities:\n%v\nwant:\n%v", identities, want)
		}
		untagged := decodeCatalog(t, testsupport.RunCLI(t, app, cli, "symbols"))
		if slices.ContainsFunc(untagged, func(symbol registry.Symbol) bool { return symbol.Name == "Tagged" }) {
			t.Fatal("catalog included Tagged without its build tag")
		}
	})

	t.Run("build registers that catalog without editing the app", func(t *testing.T) {
		outputPath := filepath.Join(dir, "instrumented")
		testsupport.RunCLI(t, app, cli, "build", ".", "-o", outputPath, "-tags", "goremote_fixture")
		registered := decodeCatalog(t, testsupport.RunCLI(t, app, outputPath))
		slices.SortFunc(registered, func(a, b registry.Symbol) int {
			return cmp.Or(cmp.Compare(a.PackagePath, b.PackagePath), cmp.Compare(a.Owner, b.Owner),
				cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
		})
		if !slices.Equal(registered, catalog) {
			t.Fatalf("compiled registry differs from CLI catalog:\n%+v\nwant:\n%+v", registered, catalog)
		}
		if !maps.Equal(originalFiles, fixtureFiles(t, app)) {
			t.Fatal("build changed files in the target source tree")
		}
		buildInfo := string(testsupport.RunCLI(t, app, "go", "version", "-m", outputPath))
		for _, toolModule := range []string{"github.com/goplus/ixgo", "github.com/spf13/cobra", "golang.org/x/tools", "golang.org/x/sys", "golang.org/x/text"} {
			if strings.Contains(buildInfo, toolModule) {
				t.Errorf("application linked CLI dependency %s", toolModule)
			}
		}
		t.Run("live discovery", func(t *testing.T) {
			testLiveDiscovery(t, cli, outputPath, app, catalog)
		})
	})

	t.Run("invalid target fails before creating a binary", func(t *testing.T) {
		outputPath := filepath.Join(dir, "invalid")
		cmd := testsupport.CLICommand(app, cli, "build", "-o", outputPath, "./missing")
		output, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(output), "missing") {
			t.Fatalf("expected a package-loading diagnostic, got %v\n%s", err, output)
		}
		if _, err := os.Stat(outputPath); !os.IsNotExist(err) {
			t.Fatalf("failed build created output: %v", err)
		}
	})
}

func decodeCatalog(t *testing.T, output []byte) []registry.Symbol {
	t.Helper()
	var symbols []registry.Symbol
	if err := json.Unmarshal(output, &symbols); err != nil {
		t.Fatalf("decode catalog: %v\n%s", err, output)
	}
	return symbols
}

func fixtureFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := os.DirFS(dir)
	files := make(map[string]string)
	err := fs.WalkDir(tree, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(tree, path)
		files[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
