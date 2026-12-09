package shell

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

// Wire names must be unique, while anonymous Go fields inherit their original
// type names. Resolve those names against the static type of each receiver.
func (s *goSession) restoreFieldSelectors(source string) string {
	if len(s.typeNames) == 0 || !strings.ContainsAny(source, ".{") {
		return source
	}
	file, fset, info, _, offset := s.checkInput(source, packageDeclaration(source))
	if file == nil {
		return source
	}
	f := fset.File(file.Pos())
	inferred := make(map[ast.Expr]types.Type)
	edits := make(map[int]string)
	for _, node := range slices.Backward(slices.Collect(ast.Preorder(file))) {
		switch node := node.(type) {
		case *ast.SelectorExpr:
			t := info.TypeOf(node.X)
			if t == nil {
				t = inferred[node.X]
			}
			if field := s.embeddedField(t, node.Sel.Name); field != nil {
				edits[f.Offset(node.Sel.Pos())-offset] = field.Name()
				inferred[node] = field.Type()
			}
		case *ast.CompositeLit:
			if node.Type == nil {
				continue
			}
			t := info.TypeOf(node.Type)
			for _, element := range node.Elts {
				pair, ok := element.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, ok := pair.Key.(*ast.Ident)
				if ok {
					if field := s.embeddedField(t, key.Name); field != nil {
						edits[f.Offset(key.Pos())-offset] = field.Name()
					}
				}
			}
		}
	}
	if len(edits) == 0 {
		return source
	}
	// Both selectors and composite keys have identifier tokens at their offsets.
	var result strings.Builder
	for start := 0; start < len(source); {
		if name := edits[start]; name != "" {
			result.WriteString(name)
			start += len(s.typeNames[name])
		} else {
			result.WriteByte(source[start])
			start++
		}
	}
	return result.String()
}

func (s *goSession) embeddedField(t types.Type, name string) *types.Var {
	if t == nil || !token.IsExported(name) {
		return nil
	}
	if field, _, _ := types.LookupFieldOrMethod(t, true, nil, name); field != nil {
		return nil
	}
	var found *types.Var
	depth := int(^uint(0) >> 1)
	for id, display := range s.typeNames {
		if display != name {
			continue
		}
		field, index, _ := types.LookupFieldOrMethod(t, true, nil, id)
		if len(index) == 0 || len(index) > depth {
			continue
		}
		if v, ok := field.(*types.Var); ok && v.Embedded() {
			if len(index) == depth {
				found = nil
			} else {
				found = v
				depth = len(index)
			}
		}
	}
	return found
}
