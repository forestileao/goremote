package shell

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"

	"goremote/internal/transport"
)

const help = `Enter Go expressions, declarations, imports, and statements.
  packages()                  List live package aliases
  symbols("users")            List remote signatures
  h(users.FindByID)           Inspect a remote symbol
  user, err := users.FindByID(42)
  import localusers "example.com/app/users"
  :type user                  Inspect a type without evaluating
  v()                         Show the last expression result
  :reset                      Clear local Go state and keep the attachment
  :quit or Ctrl+D             Leave the shell`

func (e *catalog) helper(name string, args []ast.Expr) (string, error) {
	switch {
	case name == "h" && len(args) == 0:
		return help, nil
	case name == "h" && len(args) == 1:
		pkg, symbol := e.catalogReference(args[0])
		if pkg == nil {
			return "", errors.New("use h(package.Symbol) or h(package.Type.Member)")
		}
		return catalogHelp(pkg, symbol)
	case name == "packages" && len(args) == 0:
		if len(e.aliases) == 0 {
			return "No packages in the catalog.", nil
		}
		var out strings.Builder
		for _, alias := range e.aliases {
			fmt.Fprintf(&out, "%s\t%s\n", alias, e.packages[alias].path)
		}
		return strings.TrimSuffix(out.String(), "\n"), nil
	case name == "symbols" && len(args) == 1:
		literal, ok := args[0].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return "", errors.New("symbols() expects a package alias or import path string")
		}
		key, err := strconv.Unquote(literal.Value)
		if err != nil {
			return "", err
		}
		pkg := e.packages[key]
		if pkg == nil {
			for _, p := range e.packages {
				if p.path == key {
					pkg = p
					break
				}
			}
		}
		if pkg == nil {
			return "", fmt.Errorf("unknown package %q, see packages()", key)
		}
		var out strings.Builder
		for _, entry := range pkg.entries {
			fmt.Fprintln(&out, describe(entry))
		}
		return strings.TrimSuffix(out.String(), "\n"), nil

	default:
		return "", fmt.Errorf("unknown helper or wrong arguments for %s, see h()", name)
	}
}

func (e *catalog) catalogReference(expr ast.Expr) (*packageInfo, string) {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return nil, ""
	}
	left, name := sel.X, sel.Sel.Name
	if owner, ok := left.(*ast.SelectorExpr); ok {
		left, name = owner.X, owner.Sel.Name+"."+name
	}
	if alias, ok := left.(*ast.Ident); ok {
		return e.packages[alias.Name], name
	}
	return nil, ""
}

func catalogHelp(pkg *packageInfo, name string) (string, error) {
	entry, ok := pkg.symbols[name]
	if !ok {
		return "", fmt.Errorf("unknown symbol %s.%s", pkg.path, name)
	}
	return entry.PackagePath + "." + describe(entry), nil
}

func describe(entry transport.CatalogEntry) string {
	name := entry.Name
	if entry.Owner != "" {
		name = entry.Owner + "." + name
	}
	text := name + "  " + entry.Type
	if entry.Kind == "function" {
		if entry.Call != nil {
			return text + "  [callable]"
		}
		return text + "  [unavailable]"
	}
	if entry.Kind == "constant" && entry.Value != "" {
		return text + " = " + entry.Value
	}
	return text
}

func (e *catalog) catalogCommand(source string) (string, bool, error) {
	expr, err := parser.ParseExpr(source)
	if err != nil {
		return "", false, nil
	}
	if call, ok := expr.(*ast.CallExpr); ok {
		if name, ok := call.Fun.(*ast.Ident); ok {
			switch name.Name {
			case "h", "packages", "symbols":
				value, err := e.helper(name.Name, call.Args)
				return value, true, err
			}
		}
	}
	return "", false, nil
}

func (e *catalog) hint(source string) string {
	expr, err := parser.ParseExpr(source)
	if err == nil {
		if pkg, name := e.catalogReference(expr); pkg != nil {
			if entry, ok := pkg.symbols[name]; ok && entry.Kind != "constant" && entry.Kind != "function" {
				return entry.PackagePath + "." + describe(entry)
			}
		}
	}
	return ""
}
