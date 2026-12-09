// Package shell provides the CLI's interactive catalog and expression session.
package shell

import (
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"goremote/internal/transport"
)

type packageInfo struct {
	path    string
	entries []transport.CatalogEntry
	symbols map[string]transport.CatalogEntry
	top     []string
	members map[string][]string
}

var helpers = []string{"h", "packages", "symbols", "v"}

type catalog struct {
	packages map[string]*packageInfo
	aliases  []string
}

func newCatalog(entries []transport.CatalogEntry) *catalog {
	e := &catalog{packages: make(map[string]*packageInfo)}
	byPath := make(map[string]*packageInfo)
	var paths []string
	for _, entry := range entries {
		p := byPath[entry.PackagePath]
		if p == nil {
			p = &packageInfo{
				path: entry.PackagePath, symbols: make(map[string]transport.CatalogEntry),
				members: make(map[string][]string),
			}
			byPath[p.path] = p
			paths = append(paths, p.path)
		}
		p.entries = append(p.entries, entry)
		if entry.Owner != "" {
			p.members[entry.Owner] = append(p.members[entry.Owner], entry.Name)
			p.symbols[entry.Owner+"."+entry.Name] = entry
			continue
		}
		p.symbols[entry.Name] = entry
		p.top = append(p.top, entry.Name)
	}
	slices.Sort(paths)
	for _, importPath := range paths {
		p := byPath[importPath]
		base := packageAlias(importPath)
		alias := base
		for n := 2; e.packages[alias] != nil || slices.Contains(helpers, alias); n++ {
			alias = base + "_" + strconv.Itoa(n)
		}
		slices.Sort(p.top)
		for _, names := range p.members {
			slices.Sort(names)
		}
		e.packages[alias] = p
		e.aliases = append(e.aliases, alias)
	}
	slices.Sort(e.aliases)
	return e
}

func packageAlias(importPath string) string {
	base := path.Base(importPath)
	if version, ok := strings.CutPrefix(base, "v"); ok {
		if v, err := strconv.Atoi(version); err == nil && v >= 2 && strings.Contains(importPath, "/") {
			base = path.Base(path.Dir(importPath))
		}
	}
	base = strings.Map(func(r rune) rune {
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return '_'
	}, base)
	if base == "_" || base == "" {
		return "pkg"
	}
	if !token.IsIdentifier(base) || base == "true" || base == "false" || base == "nil" {
		return "_" + base
	}
	return base
}

func (e *catalog) bindings(source string) map[string]transport.CatalogEntry {
	entries := make(map[string]transport.CatalogEntry)
	for _, ref := range qualifiedNames(source) {
		if pkg := e.packages[ref.alias]; pkg != nil {
			if entry, ok := pkg.symbols[ref.name]; ok {
				entries[ref.alias+"."+ref.name] = entry
			}
		}
	}
	return entries
}
