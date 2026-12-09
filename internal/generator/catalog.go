package generator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"go/types"
	"os"
	"slices"

	"golang.org/x/tools/go/packages"

	"goremote/registry"
)

type catalogPackage struct {
	pkg     *packages.Package
	symbols []registry.Symbol
}

// Catalog returns the exported symbols of the command and its same-module dependencies.
func Catalog(ctx context.Context, target string, buildFlags []string) ([]registry.Symbol, error) {
	catalog, err := loadCatalog(ctx, target, buildFlags)
	if err != nil {
		return nil, err
	}
	symbols := []registry.Symbol{}
	for _, entry := range catalog {
		symbols = append(symbols, entry.symbols...)
	}
	return symbols, nil
}

func loadCatalog(ctx context.Context, target string, buildFlags []string) ([]catalogPackage, error) {
	roots, err := packages.Load(&packages.Config{
		Context:    ctx,
		Mode:       packages.LoadTypes | packages.NeedDeps | packages.NeedModule,
		Env:        append(os.Environ(), "GOPACKAGESDRIVER=off"),
		BuildFlags: buildFlags,
	}, target)
	if err != nil {
		return nil, fmt.Errorf("load %q: %w", target, err)
	}
	var diagnostics []error
	for pkg := range packages.Postorder(roots) {
		for _, diagnostic := range pkg.Errors {
			diagnostics = append(diagnostics, fmt.Errorf("%s: %w", pkg.PkgPath, diagnostic))
		}
	}
	if len(diagnostics) > 0 {
		return nil, fmt.Errorf("load %q: %w", target, errors.Join(diagnostics...))
	}
	if len(roots) != 1 || roots[0].Name != "main" || roots[0].Module == nil || roots[0].PkgPath == "command-line-arguments" {
		return nil, fmt.Errorf("%q must select one main package in a Go module", target)
	}

	var catalog []catalogPackage
	for pkg := range packages.Postorder(roots) {
		if pkg.Module == nil || pkg.Module.Path != roots[0].Module.Path {
			continue
		}
		if pkg.Types == nil {
			return nil, fmt.Errorf("missing type information for %s", pkg.PkgPath)
		}
		catalog = append(catalog, catalogPackage{pkg: pkg, symbols: packageSymbols(pkg.Types)})
	}
	slices.SortFunc(catalog, func(a, b catalogPackage) int {
		return cmp.Compare(a.pkg.PkgPath, b.pkg.PkgPath)
	})
	return catalog, nil
}

func packageSymbols(pkg *types.Package) []registry.Symbol {
	scope := pkg.Scope()
	var symbols []registry.Symbol
	for _, name := range scope.Names() {
		obj := scope.Lookup(name)
		if !obj.Exported() {
			continue
		}

		symbol := registry.Symbol{PackagePath: pkg.Path(), Name: name, Type: types.TypeString(obj.Type(), packagePath)}
		switch obj := obj.(type) {
		case *types.Func:
			symbol.Kind = "function"
			symbol.Bindable = obj.Signature().TypeParams().Len() == 0
		case *types.Var:
			symbol.Kind = "variable"
		case *types.Const:
			symbol.Kind = "constant"
			symbol.Type = types.TypeString(types.Unalias(obj.Type()), packagePath)
			symbol.Value = obj.Val().ExactString()
			if base, ok := obj.Type().Underlying().(*types.Basic); ok && base.Name() != symbol.Type {
				symbol.ConstBase = base.Name()
			}
		case *types.TypeName:
			symbol.Kind = "type"
			if obj.IsAlias() {
				symbol.Kind = "alias"
				symbol.Type = types.TypeString(obj.Type().(*types.Alias).Rhs(), packagePath)
			} else {
				symbols = appendTypeMembers(symbols, obj.Type().(*types.Named))
			}
		}
		symbols = append(symbols, symbol)
	}
	slices.SortFunc(symbols, func(a, b registry.Symbol) int {
		return cmp.Or(cmp.Compare(a.Owner, b.Owner), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
	})
	return symbols
}

func appendTypeMembers(symbols []registry.Symbol, named *types.Named) []registry.Symbol {
	owner := named.Obj()
	add := func(obj types.Object, kind string) {
		if obj.Exported() {
			symbols = append(symbols, registry.Symbol{
				PackagePath: owner.Pkg().Path(), Owner: owner.Name(), Name: obj.Name(),
				Kind: kind, Type: types.ObjectString(obj, packagePath),
			})
		}
	}
	for method := range named.Methods() {
		add(method, "method")
	}
	switch underlying := named.Underlying().(type) {
	case *types.Struct:
		for field := range underlying.Fields() {
			add(field, "field")
		}
	case *types.Interface:
		for method := range underlying.ExplicitMethods() {
			add(method, "method")
		}
	}
	return symbols
}

func packagePath(pkg *types.Package) string {
	return pkg.Path()
}
