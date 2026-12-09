package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"math/big"
	"net/rpc"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/pkg"

	"goremote/internal/transport"
)

type goSession struct {
	cwd            string
	moduleMode     func() string
	packages       sync.Map
	completionFile *ast.File
	completionInfo *types.Info
	repl           *ixgo.Repl
	ctx            *ixgo.Context
	filename       string
	calls          *rpc.Client
	sessionTypes   *sessionTypes
	last           EvalOutput
	imports        []string
	types          map[string]string
	typeNames      map[string]string
	funcs          map[string]string
	importPaths    []string
	workspacePaths <-chan []string
}

const bridgePath = "goremote.local/call"
const bridgeImport = `import __goremote "goremote.local/call"`

func newGoSession(calls *rpc.Client) (*goSession, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
	types := &sessionTypes{Loader: ctx.Loader, forward: make(map[string]reflect.Type), reverse: make(map[reflect.Type]types.Type)}
	ctx.Loader = types
	ctx.BuildContext.CgoEnabled = false
	session := &goSession{
		cwd: cwd, sessionTypes: types,
		ctx: ctx, repl: ixgo.NewRepl(ctx), filename: filepath.Join(cwd, "input.go"),
		calls: calls, types: make(map[string]string), typeNames: make(map[string]string), funcs: make(map[string]string),
		importPaths: registeredImportPaths(),
	}
	session.moduleMode = sync.OnceValue(func() string {
		cmd := exec.Command("go", "env", "GOFLAGS")
		cmd.Dir = cwd
		flags, err := cmd.Output()
		if err != nil {
			return "-mod=readonly"
		}
		// Without an explicit mode, go list retains its readonly and vendor defaults.
		for _, flag := range slices.Backward(strings.Fields(string(flags))) {
			flag = strings.Trim(flag, `"'`)
			if mode, ok := strings.CutPrefix(strings.TrimLeft(flag, "-"), "mod="); ok {
				if mode == "mod" {
					return "-mod=readonly"
				}
				return ""
			}
		}
		return ""
	})
	session.workspacePaths = session.workspaceImportPaths()
	session.repl.SetFileName(session.filename)
	ctx.Lookup = func(_, path string) (string, bool) {
		pkg, err := session.resolvePackage(path)
		return pkg.dir, err == nil
	}
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "call", Path: bridgePath,
		Funcs: map[string]reflect.Value{"Invoke": reflect.ValueOf(session.invoke)},
	})
	return session, nil
}

func (s *goSession) goList(args ...string) *exec.Cmd {
	flags := []string{"list"}
	if mode := s.moduleMode(); mode != "" {
		flags = append(flags, mode)
	}
	cmd := exec.Command("go", append(flags, args...)...)
	cmd.Dir = s.cwd
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	return cmd
}

type loadablePackage struct {
	name string
	dir  string
}

func (s *goSession) resolvePackage(importPath string) (loadablePackage, error) {
	if cached, ok := s.packages.Load(importPath); ok {
		return cached.(loadablePackage), nil
	}
	if pkg, ok := ixgo.LookupPackage(importPath); ok {
		return loadablePackage{name: pkg.Name}, nil
	}
	if importPath == "unsafe" {
		return loadablePackage{name: "unsafe"}, nil
	}
	cmd := s.goList("-f={{.Name}}\n{{.Dir}}", "--", importPath)
	output, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) != 0 {
			return loadablePackage{}, errors.New(strings.TrimSpace(string(exit.Stderr)))
		}
		return loadablePackage{}, err
	}
	name, dir, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
	if name == "main" {
		return loadablePackage{}, fmt.Errorf("%q is a program", importPath)
	}
	pkg := loadablePackage{name: name, dir: dir}
	s.packages.Store(importPath, pkg)
	return pkg, nil
}

func (s *goSession) normalizeImports(source string) (string, error) {
	const header = "package main\n"
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "input.go", header+source, parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	for _, imp := range slices.Backward(file.Imports) {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return "", err
		}
		pkg, err := s.resolvePackage(importPath)
		if err != nil {
			return "", fmt.Errorf("import %q: %w", importPath, err)
		}
		if imp.Name == nil && pkg.name != path.Base(importPath) {
			at := fset.Position(imp.Path.Pos()).Offset - len(header)
			source = source[:at] + pkg.name + " " + source[at:]
		}
	}
	return source, nil
}

func (s *goSession) Evaluate(input EvalInput, reply *EvalOutput) error {
	*reply = s.evaluate(input)
	s.completionFile, s.completionInfo = nil, nil
	return nil
}

func (s *goSession) evaluate(input EvalInput) EvalOutput {
	if !input.Inspect && lastResultCall(input.Source) {
		if len(s.last.Value) == 0 && s.last.Text == "" {
			return EvalOutput{Error: "there is no previous result"}
		}
		return s.last
	}
	refs := s.remoteReferences(input.Source, input.Bindings)
	if input.Hint != "" && len(refs) > 0 {
		return EvalOutput{Text: input.Hint}
	}
	source, err := s.bind(input.Source, input.Bindings, refs)
	if err != nil {
		return EvalOutput{Error: err.Error()}
	}
	source = s.restoreFieldSelectors(source)
	if input.Inspect {
		expr, err := s.inspect(source)
		if err != nil {
			return EvalOutput{Error: err.Error()}
		}
		return EvalOutput{Text: s.typeString(expr)}
	}

	if _, err := parser.ParseExpr(source); err == nil {
		if value, err := s.inspectValue(source); err == nil && value.Value != nil {
			return s.remember(constantOutput(value.Value))
		}
	}

	normalized, imports := prepareInput(source)
	if imports {
		normalized, err = s.normalizeImports(normalized)
		if err != nil {
			return EvalOutput{Error: err.Error()}
		}
	}
	_, out, err := s.repl.Eval(normalized)
	if err != nil {
		return EvalOutput{Error: s.errorMessage(err, normalized)}
	}
	s.sessionTypes.remember(s.repl.Interp())
	if imports {
		s.imports = append(s.imports, normalized)
	}
	if len(out) == 0 {
		return EvalOutput{}
	}
	values := make([]any, len(out))
	for i, result := range out {
		values[i] = result.Value
		if n, ok := values[i].(constant.Value); ok {
			if len(out) == 1 {
				return s.remember(constantOutput(n))
			}
			switch n.Kind() {
			case constant.Int:
				values[i] = json.Number(n.ExactString())
			case constant.Float:
				return s.remember(EvalOutput{Text: n.ExactString()})
			case constant.Complex:
				return s.remember(EvalOutput{Text: n.ExactString()})
			default:
				values[i] = constant.Val(n)
			}
		}
		if e, ok := values[i].(error); ok {
			values[i] = e.Error()
		}
	}
	var value any = values
	if len(values) == 1 {
		value = values[0]
	}
	if raw, err := json.Marshal(value); err == nil {
		return s.remember(EvalOutput{Value: raw})
	}
	return s.remember(EvalOutput{Text: fmt.Sprintf("%#v", value)})
}

func lastResultCall(input string) bool {
	if !strings.HasPrefix(input, "v") {
		return false
	}
	expr, _ := parser.ParseExpr(input)
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	name, ok := call.Fun.(*ast.Ident)
	return ok && name.Name == "v"
}

func constantOutput(value constant.Value) EvalOutput {
	switch value.Kind() {
	case constant.Int:
		return EvalOutput{Value: json.RawMessage(value.ExactString())}
	case constant.Float:
		if rational, ok := new(big.Rat).SetString(value.ExactString()); ok {
			if digits, exact := rational.FloatPrec(); exact && digits < 256 {
				return EvalOutput{Value: json.RawMessage(rational.FloatString(digits))}
			}
		}
		return EvalOutput{Text: value.ExactString()}
	case constant.Complex:
		return EvalOutput{Text: value.ExactString()}
	default:
		raw, _ := json.Marshal(constant.Val(value))
		return EvalOutput{Value: raw}
	}
}

func (s *goSession) remember(reply EvalOutput) EvalOutput {
	s.last = reply
	return reply
}

func variableDeclarations(file *ast.File) bool {
	hasVar := false
	for _, decl := range file.Decls {
		d, ok := decl.(*ast.GenDecl)
		if !ok || d.Tok == token.IMPORT {
			return false
		}
		hasVar = hasVar || d.Tok == token.VAR
	}
	return hasVar
}

func packageDeclaration(source string) bool {
	file, err := parser.ParseFile(token.NewFileSet(), "", "package main\n"+source, parser.SkipObjectResolution)
	return err == nil && len(file.Decls) > 0 && !variableDeclarations(file)
}

func prepareInput(source string) (string, bool) {
	file, err := parser.ParseFile(token.NewFileSet(), "", "package main\n"+source, parser.SkipObjectResolution)
	if err == nil && len(file.Decls) > 0 && !variableDeclarations(file) {
		return source, len(file.Imports) != 0
	}
	if expr, err := parser.ParseExpr(source); err == nil {
		if unary, ok := expr.(*ast.UnaryExpr); ok && unary.Op == token.ARROW {
			return "(" + source + ")", false
		}
		return source, false
	}

	const header = "package main\nfunc main() {\n"
	fset := token.NewFileSet()
	file, err = parser.ParseFile(fset, "", header+source+"\n}", parser.SkipObjectResolution)
	if err != nil || len(file.Decls) != 1 {
		return source, false
	}
	body := file.Decls[0].(*ast.FuncDecl).Body.List
	if len(body) == 0 {
		return source, false
	}

	for _, stmt := range slices.Backward(body) {
		switch stmt.(type) {
		case *ast.BlockStmt:
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
			if len(body) == 1 {
				continue
			}
		default:
			continue
		}
		first := fset.Position(stmt.Pos()).Offset - len(header)
		end := fset.Position(stmt.End()).Offset - len(header)
		source = source[:first] + "func(){" + source[first:end] + "}()" + source[end:]
	}

	// Taking the address at declaration keeps locals in the same SSA slots
	// when a later input captures them or takes their address.
	var names []string
	for _, stmt := range body {
		switch stmt := stmt.(type) {
		case *ast.AssignStmt:
			if stmt.Tok != token.DEFINE {
				continue
			}
			for _, lhs := range stmt.Lhs {
				if name, ok := lhs.(*ast.Ident); ok && name.Name != "_" {
					names = append(names, name.Name)
				}
			}
		case *ast.DeclStmt:
			if decl, ok := stmt.Decl.(*ast.GenDecl); ok && decl.Tok == token.VAR {
				for _, spec := range decl.Specs {
					for _, name := range spec.(*ast.ValueSpec).Names {
						if name.Name != "_" {
							names = append(names, name.Name)
						}
					}
				}
			}
		}
	}
	for _, name := range names {
		source += "\n__ixgo_repl_used__(&" + name + ")"
	}
	switch body[0].(type) {
	case *ast.BlockStmt, *ast.DeclStmt:
		source = "; " + source
	case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
		if len(body) > 1 {
			source = "; " + source
		}
	}
	return source, false
}

type qualifiedName struct {
	start, end  int
	alias, name string
}

func qualifiedNames(source string) []qualifiedName {
	fset := token.NewFileSet()
	file := fset.AddFile("", -1, len(source))
	var scan scanner.Scanner
	scan.Init(file, []byte(source), nil, 0)
	var names []qualifiedName
	var alias, member string
	var start, end int
	var first, second token.Token
	for {
		pos, next, word := scan.Scan()
		if next == token.EOF {
			break
		}
		if first == token.IDENT && second == token.PERIOD && next == token.IDENT && alias != "" {
			names = append(names, qualifiedName{start: start, end: file.Offset(pos) + len(word), alias: alias, name: word})
			word = "" // The selector's member is not another package alias.
		}
		first, second = second, next
		start, end = end, file.Offset(pos)
		alias, member = member, word
	}
	return names
}

func (s *goSession) typeString(t types.Type) string {
	text := types.TypeString(t, func(pkg *types.Package) string {
		if pkg.Path() == "main" {
			return ""
		}
		return pkg.Name()
	})
	for name, id := range s.types {
		text = strings.ReplaceAll(text, id, name[strings.LastIndexByte(name, '/')+1:])
	}
	return text
}

func (s *goSession) inspect(source string) (types.Type, error) {
	value, err := s.inspectValue(source)
	return value.Type, err
}

func (s *goSession) inspectValue(source string) (types.TypeAndValue, error) {
	expr, err := parser.ParseExpr(source)
	if err != nil {
		return types.TypeAndValue{}, err
	}
	file, fset, info, errs := s.checkSource(source)
	if file == nil {
		return types.TypeAndValue{}, errs[0]
	}
	main := file.Decls[len(file.Decls)-1].(*ast.FuncDecl)
	last := main.Body.List[len(main.Body.List)-1].(*ast.ExprStmt).X
	for _, err := range errs {
		if !strings.HasSuffix(err.Error(), "is not used") {
			if e, ok := err.(types.Error); ok && fset.Position(e.Pos).Line < fset.Position(last.Pos()).Line {
				continue
			}
			return types.TypeAndValue{}, err
		}
	}
	if value, ok := info.Types[last]; ok {
		return value, nil
	}
	return types.TypeAndValue{}, fmt.Errorf("could not resolve type of %s", types.ExprString(expr))
}

func (s *goSession) checkSource(extra string) (*ast.File, *token.FileSet, *types.Info, []error) {
	file, fset, info, errs, _ := s.checkInput(extra, false)
	return file, fset, info, errs
}

// checkInput returns the start offset of extra in the file checked by go/types.
func (s *goSession) checkInput(extra string, packageLevel bool) (*ast.File, *token.FileSet, *types.Info, []error, int) {
	source := s.repl.Source()
	if source == "" {
		source = "package main\nfunc main() {\n}\n"
	}
	var offset int
	if extra != "" {
		at := strings.LastIndexByte(source, '}')
		if packageLevel {
			at = strings.LastIndex(source, "func main() {")
		}
		offset = at + 1
		source = source[:at] + "\n" + extra + "\n" + source[at:]
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "input.go", source, parser.SkipObjectResolution)
	if err != nil {
		return nil, fset, nil, []error{err}, 0
	}
	imported := make(map[string]bool)
	for _, imp := range file.Imports {
		imported[importKey(imp)] = true
	}
	for _, source := range s.imports {
		imps, err := parser.ParseFile(fset, "imports.go", "package main\n"+source, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		for _, spec := range imps.Imports {
			if key := importKey(spec); !imported[key] {
				file.Decls = append([]ast.Decl{&ast.GenDecl{Tok: token.IMPORT, Specs: []ast.Spec{spec}}}, file.Decls...)
				imported[key] = true
			}
		}
	}
	var errs []error
	cfg := types.Config{
		Importer: ixgo.NewImporter(s.ctx), DisableUnusedImportCheck: true,
		Error: func(err error) { errs = append(errs, err) },
	}
	info := &types.Info{
		Types:     make(map[ast.Expr]types.TypeAndValue),
		Scopes:    make(map[ast.Node]*types.Scope),
		Defs:      make(map[*ast.Ident]types.Object),
		Implicits: make(map[ast.Node]types.Object),
	}
	builtin, err := ixgo.ParseBuiltin(fset, "main")
	if err != nil {
		return nil, fset, nil, []error{err}, 0
	}
	_, _ = cfg.Check("main", fset, []*ast.File{builtin, file}, info)
	return file, fset, info, errs, offset
}

func importKey(imp *ast.ImportSpec) string {
	name := path.Base(strings.Trim(imp.Path.Value, `"`+"`"))
	if imp.Name != nil {
		name = imp.Name.Name
	}
	return name + " " + imp.Path.Value
}

func (s *goSession) errorMessage(err error, source string) string {
	var pos token.Position
	var message string
	var typeErr types.Error
	var parseErr scanner.ErrorList
	switch {
	case errors.As(err, &typeErr):
		pos = typeErr.Fset.Position(typeErr.Pos)
		message = typeErr.Msg
	case errors.As(err, &parseErr) && len(parseErr) > 0:
		pos = parseErr[0].Pos
		message = parseErr[0].Msg
	default:
		return err.Error()
	}
	// iXGo reports positions in main after preceding inputs and imports.
	if pos.IsValid() {
		previous := s.repl.Source()
		start := max(6, strings.Count(previous, "\n"))
		var scan scanner.Scanner
		file := token.NewFileSet().AddFile("", -1, len(source))
		scan.Init(file, []byte(source), nil, 0)
		_, first, _ := scan.Scan()
		switch first {
		case token.CONST, token.TYPE, token.VAR, token.FUNC:
			if main := strings.LastIndex(previous, "\nfunc main() {"); main >= 0 {
				start = strings.Count(previous[:main], "\n") + 2
			} else {
				start = 4
			}
		case token.IF, token.FOR, token.SWITCH, token.SELECT:
			start++
		}
		if strings.HasPrefix(source, "; ") && pos.Line == start {
			pos.Column = max(1, pos.Column-2)
		}
		return fmt.Sprintf("input:%d:%d: %s", max(1, pos.Line-start+1), pos.Column, message)
	}
	return message
}

func (s *goSession) invoke(symbol string, args, outputs []any) error {
	if args == nil {
		args = []any{}
	}
	data, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	var reply CallOutput
	if err := s.calls.Call("App.Invoke", CallInput{symbol, data}, &reply); err != nil {
		panic(err)
	}
	if reply.Failure != "" {
		panic(errors.New(reply.Failure))
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(reply.Results, &raw); err != nil || len(raw) != len(outputs) {
		panic(errors.New("remote results no longer match the call signature"))
	}
	for i, destination := range outputs {
		if err := json.Unmarshal(raw[i], destination); err != nil {
			panic(fmt.Errorf("decode result %d: %w", i+1, err))
		}
	}
	if reply.Application {
		return errors.New(reply.Message)
	}
	return nil
}

func (s *goSession) remoteReferences(source string, entries map[string]transport.CatalogEntry) []qualifiedName {
	if len(entries) == 0 {
		return nil
	}
	refs := qualifiedNames(source)
	if len(refs) == 0 {
		return nil
	}
	file, fset, info, _, offset := s.checkInput(source, packageDeclaration(source))
	if file == nil {
		return nil
	}
	scope := info.Scopes[file]
	return slices.DeleteFunc(refs, func(ref qualifiedName) bool {
		pos := fset.File(file.Pos()).Pos(offset + ref.start)
		if scope := scope.Innermost(pos); scope != nil {
			owner, object := scope.LookupParent(ref.alias, pos)
			return object != nil && owner != types.Universe
		}
		return true
	})
}

func (s *goSession) bind(source string, entries map[string]transport.CatalogEntry, names []qualifiedName) (string, error) {
	for _, ref := range names {
		key := ref.alias + "." + ref.name
		entry, ok := entries[key]
		if !ok || entry.Kind != "function" {
			continue
		}
		if err := s.loadFunction(entry, key); err != nil {
			return "", err
		}
	}

	var output strings.Builder
	start := 0
	for _, ref := range names {
		key := ref.alias + "." + ref.name
		entry, ok := entries[key]
		if !ok {
			continue
		}
		var replacement string
		switch entry.Kind {
		case "function":
			replacement = s.funcs[key]
		case "type":
			name := entry.PackagePath + "." + entry.Name
			if s.types[name] == "" {
				var sig transport.Signature
				if err := s.calls.Call("App.Describe", "type:"+name, &sig); err != nil {
					return "", err
				}
				if err := s.loadTypes(sig.Types); err != nil {
					return "", err
				}
			}
			replacement = s.types[name]
		case "constant":
			var err error
			replacement, err = s.remoteConstant(entry)
			if err != nil {
				return "", err
			}
		}
		if replacement != "" {
			output.WriteString(source[start:ref.start])
			output.WriteString(replacement)
			start = ref.end
		}
	}
	return output.String() + source[start:], nil
}

func safeConstant(value string) bool {
	fset := token.NewFileSet()
	var scan scanner.Scanner
	scan.Init(fset.AddFile("", -1, len(value)), []byte(value), nil, 0)
	for {
		_, tok, word := scan.Scan()
		switch tok {
		case token.EOF:
			return true
		case token.IDENT:
			if word != "true" && word != "false" {
				return false
			}
		case token.INT, token.FLOAT, token.IMAG, token.CHAR, token.STRING,
			token.SUB, token.ADD, token.QUO, token.LPAREN, token.RPAREN, token.SEMICOLON:
		default:
			return false
		}
	}
}

func (s *goSession) loadFunction(entry transport.CatalogEntry, key string) error {
	if s.funcs[key] != "" {
		return nil
	}
	symbol := entry.PackagePath + "." + entry.Name
	var sig transport.Signature
	if err := s.calls.Call("App.Describe", symbol, &sig); err != nil {
		return err
	}
	if err := s.loadTypes(sig.Types); err != nil {
		return err
	}
	if len(s.funcs) == 0 {
		if _, _, err := s.repl.Eval(bridgeImport); err != nil {
			return err
		}
	}
	for _, typeName := range slices.Concat(sig.Args, sig.Results) {
		if !validWireType(typeName) {
			return errors.New("invalid remote call signature")
		}
	}
	ident := fmt.Sprintf("__goremoteFunc%d", len(s.funcs))
	if _, _, err := s.repl.Eval(wireFunction(ident, symbol, sig)); err != nil {
		return fmt.Errorf("bind %s: %w", key, err)
	}
	s.funcs[key] = ident
	return nil
}

func (s *goSession) loadTypes(types []transport.Snapshot) error {
	var defs strings.Builder
	newTypes := make(map[string]string)
	for _, snapshot := range types {
		if s.typeNames[snapshot.ID] != "" {
			continue
		}
		if !snapshotID(snapshot.ID) || !validWireType(snapshot.Layout) {
			return errors.New("invalid remote type layout")
		}
		name := snapshot.Path + "." + snapshot.Name
		if snapshot.Alias {
			fmt.Fprintf(&defs, "%s = %s\n", snapshot.ID, snapshot.Layout)
		} else if existing := s.types[name]; existing != "" {
			fmt.Fprintf(&defs, "%s = %s\n", snapshot.ID, existing)
		} else {
			fmt.Fprintf(&defs, "%s %s\n", snapshot.ID, snapshot.Layout)
			newTypes[name] = snapshot.ID
		}
	}
	if defs.Len() != 0 {
		if _, _, err := s.repl.Eval("type (\n" + defs.String() + ")"); err != nil {
			return fmt.Errorf("load remote types: %w", err)
		}
		for name, id := range newTypes {
			s.types[name] = id
		}
		for _, snapshot := range types {
			s.typeNames[snapshot.ID] = snapshot.Name
		}
	}
	return nil
}

func wireFunction(ident, symbol string, sig transport.Signature) string {
	var out bytes.Buffer
	var args, results, values, destinations []string
	for i, typeName := range sig.Args {
		name := fmt.Sprintf("arg%d", i)
		args = append(args, name+" "+typeName)
		values = append(values, name)
	}
	for i, typeName := range sig.Results {
		name := fmt.Sprintf("result%d", i)
		results = append(results, name+" "+typeName)
		destinations = append(destinations, "&"+name)
	}
	invoke := fmt.Sprintf("__goremote.Invoke(%q, []any{%s}, []any{%s})",
		symbol, strings.Join(values, ", "), strings.Join(destinations, ", "))
	body := "if failure := " + invoke + "; failure != nil { panic(failure) }"
	if sig.HasError {
		results = append(results, "err error")
		body = "err = " + invoke
	}
	fmt.Fprintf(&out, "func %s(%s) (%s) { %s; return }",
		ident, strings.Join(args, ", "), strings.Join(results, ", "), body)
	return out.String()
}

func snapshotID(name string) bool {
	hash, ok := strings.CutPrefix(name, "GoRemoteType")
	if !ok {
		hash, ok = strings.CutPrefix(name, "__goremoteType")
	}
	if !ok || len(hash) != 32 {
		return false
	}
	for _, ch := range hash {
		if !strings.ContainsRune("0123456789abcdef", ch) {
			return false
		}
	}
	return true
}

func validWireType(text string) bool {
	expr, err := parser.ParseExpr(text)
	return err == nil && wireType(expr)
}

func wireType(expr ast.Expr) bool {
	switch expr := expr.(type) {
	case *ast.Ident:
		return validWireIdent(expr.Name)
	case *ast.StarExpr:
		return wireType(expr.X)
	case *ast.MapType:
		return wireType(expr.Key) && wireType(expr.Value)
	case *ast.ArrayType:
		n, ok := expr.Len.(*ast.BasicLit)
		return (expr.Len == nil || (ok && n.Kind == token.INT)) && wireType(expr.Elt)
	case *ast.StructType:
		for _, field := range expr.Fields.List {
			if !wireType(field.Type) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func validWireIdent(name string) bool {
	if snapshotID(name) {
		return true
	}
	obj, ok := types.Universe.Lookup(name).(*types.TypeName)
	if !ok {
		return false
	}
	_, ok = obj.Type().Underlying().(*types.Basic)
	return ok
}
