package shell

import (
	"fmt"
	"go/parser"
	"go/token"
	"go/types"
	"strings"

	"goremote/internal/transport"
)

func (s *goSession) remoteConstant(entry transport.CatalogEntry) (string, error) {
	base := entry.ConstBase
	if base == "" {
		base = entry.Type
	}
	if _, err := parser.ParseExpr(entry.Value); err != nil || !safeConstant(entry.Value) {
		return "", fmt.Errorf("invalid remote constant %s", entry.Name)
	}
	value := entry.Value
	switch base {
	case "float32", "float64", "untyped float":
		value = floatConstant(value)
	case "complex64", "complex128", "untyped complex":
		parts := strings.TrimSuffix(strings.TrimPrefix(value, "("), "i)")
		real, imag, ok := strings.Cut(parts, " + ")
		if !ok {
			return "", fmt.Errorf("invalid remote complex constant %s", entry.Name)
		}
		value = "(" + floatConstant(real) + "+(" + floatConstant(imag) + ")*1i)"
	case "untyped rune":
		value = "'\\x00'+(" + value + ")"
	}
	if strings.HasPrefix(entry.Type, "untyped ") {
		return "(" + value + ")", nil
	}

	name := entry.Type
	if obj, ok := types.Universe.Lookup(name).(*types.TypeName); !ok || obj.Type() == nil {
		path, short, ok := cutTypeName(name)
		if !ok || !validWireIdent(base) || snapshotID(base) {
			return "", fmt.Errorf("remote constant %s needs its named type metadata", entry.Name)
		}
		if s.types[name] == "" {
			snapshot := transport.Snapshot{ID: transport.SnapshotID(path, short), Path: path, Name: short, Layout: base}
			if err := s.loadTypes([]transport.Snapshot{snapshot}); err != nil {
				return "", err
			}
		}
		name = s.types[name]
	} else if _, ok := obj.Type().Underlying().(*types.Basic); !ok {
		return "", fmt.Errorf("invalid remote constant type %s", name)
	}
	return name + "(" + value + ")", nil
}

func cutTypeName(name string) (string, string, bool) {
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 || !token.IsIdentifier(name[dot+1:]) {
		return "", "", false
	}
	return name[:dot], name[dot+1:], true
}

func floatConstant(exact string) string {
	numerator, denominator, fraction := strings.Cut(exact, "/")
	if !strings.ContainsAny(numerator, ".eEpP") {
		numerator += ".0"
	}
	if fraction {
		return "(" + numerator + "/" + denominator + ")"
	}
	return numerator
}
