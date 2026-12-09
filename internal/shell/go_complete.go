package shell

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"github.com/goplus/ixgo"
)

type CompletionInput struct {
	Base   string
	Prefix string
	Import bool
	Before string
}

type CompletionOutput struct {
	Items    []CompletionItem
	Resolved bool
}

type CompletionItem struct {
	Name  string
	Label string
	Call  bool
}

func (s *goSession) Complete(input CompletionInput, reply *CompletionOutput) error {
	out := &reply.Items
	if input.Import {
		select {
		case paths := <-s.workspacePaths:
			s.importPaths = append(s.importPaths, paths...)
			slices.Sort(s.importPaths)
			s.importPaths = slices.Compact(s.importPaths)
			s.workspacePaths = nil
		default:
		}
		for _, path := range prefixMatches(s.importPaths, input.Prefix) {
			*out = append(*out, CompletionItem{Name: path})
		}
		return nil
	}

	if s.completionFile == nil {
		s.completionFile, _, s.completionInfo, _ = s.checkSource("")
	}
	file, info := s.completionFile, s.completionInfo
	if file == nil {
		return nil
	}
	main := file.Decls[len(file.Decls)-1].(*ast.FuncDecl)
	objects := make(map[string]types.Object)
	for _, node := range file.Decls {
		if decl, ok := node.(*ast.GenDecl); ok {
			for _, spec := range decl.Specs {
				if imp, ok := spec.(*ast.ImportSpec); ok {
					var object types.Object
					if imp.Name != nil {
						object = info.Defs[imp.Name]
					} else {
						object = info.Implicits[imp]
					}
					if object != nil {
						objects[object.Name()] = object
					}
				}
			}
		}
	}
	for _, scope := range []*types.Scope{info.Scopes[file], info.Scopes[main.Type]} {
		if scope == nil {
			continue
		}
		for _, name := range scope.Names() {
			objects[name] = scope.Lookup(name)
		}
	}
	for id, object := range info.Defs {
		if object != nil && id != main.Name && object.Parent() != nil && object.Parent().Parent() == info.Scopes[file] {
			objects[id.Name] = object
		}
	}

	// Pending input can introduce another scope before a nested expression.
	if input.Before != "" {
		if f, _, pending, _ := s.checkSource(input.Before); f != nil {
			for name, object := range terminalScope(f, pending) {
				objects[name] = object
			}
		}
	}

	if input.Base != "" {
		if p, ok := objects[input.Base].(*types.PkgName); ok {
			reply.Resolved = true
			scope := p.Imported().Scope()
			for _, name := range scope.Names() {
				if token.IsExported(name) {
					s.addCompletion(out, input.Prefix, scope.Lookup(name))
				}
			}
			return nil
		}
		var t types.Type
		if obj := objects[input.Base]; obj != nil {
			reply.Resolved = true
			t = obj.Type()
		} else {
			t, _ = s.inspect(s.restoreFieldSelectors(input.Base))
		}
		if t == nil {
			return nil
		}
		reply.Resolved = true
		s.members(out, input.Prefix, t)
		return nil
	}

	for _, object := range objects {
		s.addCompletion(out, input.Prefix, object)
	}
	return nil
}

func terminalScope(file *ast.File, info *types.Info) map[string]types.Object {
	objects := make(map[string]types.Object)
	// The synthetic end marker is inserted at the cursor inside the innermost
	// unfinished scope. Definitions after it are invisible.
	var marker *ast.Ident
	ast.Inspect(file, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == "__goremoteCompletion" {
			marker = id
		}
		return true
	})
	if marker == nil {
		return objects
	}
	main := file.Decls[len(file.Decls)-1].(*ast.FuncDecl)
	scope := info.Scopes[main.Type]
	if scope == nil {
		return objects
	}
	for scope = scope.Innermost(marker.Pos()); scope != nil; scope = scope.Parent() {
		for _, name := range scope.Names() {
			if obj := scope.Lookup(name); objects[name] == nil && obj.Pos() < marker.Pos() {
				objects[name] = obj
			}
		}
	}
	return objects
}

func (s *goSession) members(out *[]CompletionItem, prefix string, t types.Type) {
	for member := range types.NewMethodSet(t).Methods() {
		s.addCompletion(out, prefix, member.Obj())
	}
	if _, ok := t.Underlying().(*types.Pointer); !ok {
		for member := range types.NewMethodSet(types.NewPointer(t)).Methods() {
			if member := member.Obj(); !slices.ContainsFunc(*out, func(item CompletionItem) bool { return item.Name == member.Name() }) {
				s.addCompletion(out, prefix, member)
			}
		}
	}
	seen := make(map[types.Type]bool)
	var visit func(types.Type)
	visit = func(current types.Type) {
		if p, ok := current.Underlying().(*types.Pointer); ok {
			current = p.Elem()
		}
		st, ok := current.Underlying().(*types.Struct)
		if !ok || seen[st] {
			return
		}
		seen[st] = true
		for field := range st.Fields() {
			if match, _, _ := types.LookupFieldOrMethod(t, true, field.Pkg(), field.Name()); match == field {
				s.addCompletion(out, prefix, field)
			}
			if field.Embedded() {
				visit(field.Type())
			}
		}
	}
	visit(t)
}

func (s *goSession) addCompletion(out *[]CompletionItem, prefix string, obj types.Object) {
	if obj == nil {
		return
	}
	name := obj.Name()
	if field, ok := obj.(*types.Var); ok && field.Embedded() && s.typeNames[name] != "" {
		name = s.typeNames[name]
		if !token.IsExported(name) {
			return
		}
	}
	if !strings.HasPrefix(name, prefix) || strings.HasPrefix(name, "__") || snapshotID(name) {
		return
	}
	item := CompletionItem{Name: name}
	if obj.Type() != nil {
		item.Label = " " + s.typeString(obj.Type())
	}
	_, item.Call = obj.(*types.Func)
	if _, ok := obj.(*types.Builtin); ok {
		item.Call = true
	}
	*out = append(*out, item)
}

func (s *goSession) workspaceImportPaths() <-chan []string {
	result := make(chan []string, 1)
	go func() {
		patterns := []string{"./..."}
		modules := s.goList("-m", "-f={{if .Main}}{{.Dir}}{{end}}")
		if out, err := modules.Output(); err == nil {
			patterns = nil
			for _, dir := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if dir != "" {
					patterns = append(patterns, dir+"/...")
				}
			}
		}
		if len(patterns) == 0 {
			result <- nil
			return
		}
		args := append([]string{"-deps", "-e", "-f={{.ImportPath}}", "--"}, patterns...)
		cmd := s.goList(args...)
		out, err := cmd.Output()
		if err != nil {
			result <- nil
			return
		}
		result <- slices.DeleteFunc(strings.Fields(string(out)), func(path string) bool {
			return strings.HasPrefix(path, "_") || path == "command-line-arguments"
		})
	}()
	return result
}

func (w *shellWorker) complete(input CompletionInput) CompletionOutput {
	if w == nil {
		return CompletionOutput{}
	}
	var reply CompletionOutput
	if err := w.client.Call("Go.Complete", input, &reply); err != nil {
		return CompletionOutput{}
	}
	return reply
}

func registeredImportPaths() []string {
	paths := ixgo.PackageList()
	slices.Sort(paths)
	return slices.DeleteFunc(paths, func(path string) bool {
		return strings.Contains(path, "/internal/") || strings.HasPrefix(path, "internal/") ||
			strings.HasPrefix(path, "goremote.local/")
	})
}
