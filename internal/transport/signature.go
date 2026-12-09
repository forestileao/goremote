package transport

import (
	"context"
	"crypto/sha256"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Signature describes the Go types of the JSON arguments and results of an allowed call.
type Signature struct {
	Args     []string   `json:"args,omitempty"`
	Results  []string   `json:"results,omitempty"`
	HasError bool       `json:"has_error,omitempty"`
	Types    []Snapshot `json:"types,omitempty"`
	mainPath string
}

// Snapshot describes a named type and its JSON layout as a Go type expression.
// ID is an identifier shared by all signatures that refer to this type.
type Snapshot struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Name   string `json:"name"`
	Layout string `json:"layout"`
	Alias  bool   `json:"alias,omitempty"`
}

func (i *invoker) signature(req request) response {
	if i == nil {
		return callFailure("calls are disabled")
	}
	if name, ok := strings.CutPrefix(req.Symbol, "type:"); ok {
		return i.describeType(name)
	}
	target, ok := i.targets[req.Symbol]
	if !ok {
		return callFailure("function is not allowed or supported")
	}
	sig := &Signature{HasError: target.hasError, mainPath: packagePath(req.Symbol)}
	named := make(map[reflect.Type]string)
	for _, arg := range target.args {
		sig.Args = append(sig.Args, sig.snapshot(arg, named))
	}
	t := target.fn.Type()
	n := t.NumOut()
	if target.hasError {
		n--
	}
	for j := range n {
		sig.Results = append(sig.Results, sig.snapshot(t.Out(j), named))
	}
	return response{Version: version, Signature: sig}
}

func (i *invoker) describeType(name string) response {
	i.typesOnce.Do(func() {
		i.types = make(map[string]reflect.Type)
		visited := make(map[reflect.Type]bool)
		var visit func(reflect.Type, string)
		visit = func(t reflect.Type, mainPath string) {
			if visited[t] {
				return
			}
			visited[t] = true
			if t.PkgPath() != "" && t.Name() != "" {
				i.types[snapshotPath(t, mainPath)+"."+t.Name()] = t
			}
			switch t.Kind() {
			case reflect.Pointer, reflect.Slice, reflect.Array:
				visit(t.Elem(), mainPath)
			case reflect.Map:
				visit(t.Key(), mainPath)
				visit(t.Elem(), mainPath)
			case reflect.Struct:
				for field := range t.Fields() {
					if snapshotField(field) {
						visit(field.Type, mainPath)
					}
				}
			}
		}
		for symbol, target := range i.targets {
			t := target.fn.Type()
			results := slices.Collect(t.Outs())
			if target.hasError {
				results = results[:len(results)-1]
			}
			for _, typ := range slices.Concat(target.args, results) {
				visit(typ, packagePath(symbol))
			}
		}
	})
	t := i.types[name]
	if t == nil {
		return callFailure("type is unavailable in the allowed call signatures")
	}
	sig := &Signature{mainPath: packagePath(name)}
	sig.snapshot(t, make(map[reflect.Type]string))
	return response{Version: version, Signature: sig}
}

func packagePath(symbol string) string {
	if dot := strings.LastIndexByte(symbol, '.'); dot >= 0 {
		return symbol[:dot]
	}
	return ""
}

func snapshotPath(t reflect.Type, mainPath string) string {
	if t.PkgPath() == "main" {
		return mainPath
	}
	return t.PkgPath()
}

func snapshotField(field reflect.StructField) bool {
	return field.Tag.Get("json") != "-" && (field.IsExported() || field.Anonymous)
}

func (s *Signature) snapshot(t reflect.Type, named map[reflect.Type]string) string {
	if t.PkgPath() == "" || t.Name() == "" {
		return s.layout(t, named)
	}
	if id := named[t]; id != "" {
		return id
	}
	path := snapshotPath(t, s.mainPath)
	id := SnapshotID(path, t.Name())
	named[t] = id
	body := s.layout(t, named)
	s.Types = append(s.Types, Snapshot{ID: id, Path: path, Name: t.Name(), Layout: body})
	return id
}

func SnapshotID(path, name string) string {
	digest := sha256.Sum256([]byte(path + "\x00" + name))
	return fmt.Sprintf("GoRemoteType%x", digest[:16])
}

func (s *Signature) layout(t reflect.Type, named map[reflect.Type]string) string {
	switch t.Kind() {
	case reflect.Array:
		return fmt.Sprintf("[%d]%s", t.Len(), s.snapshot(t.Elem(), named))
	case reflect.Pointer:
		return "*" + s.snapshot(t.Elem(), named)
	case reflect.Slice:
		return "[]" + s.snapshot(t.Elem(), named)
	case reflect.Map:
		return "map[" + s.snapshot(t.Key(), named) + "]" + s.snapshot(t.Elem(), named)
	case reflect.Struct:
		var out strings.Builder
		out.WriteString("struct {")
		for j := range t.NumField() {
			field := t.Field(j)
			if !snapshotField(field) {
				continue
			}
			name := s.snapshot(field.Type, named)
			tag := string(field.Tag)
			if !field.Anonymous {
				fmt.Fprintf(&out, " %s %s", field.Name, name)
			} else {
				embedded := field.Type
				if embedded.Kind() == reflect.Pointer {
					embedded = embedded.Elem()
				}
				if field.Name != embedded.Name() {
					prefix, target := "", name
					if rest, pointer := strings.CutPrefix(name, "*"); pointer {
						prefix, target = "*", rest
					}
					alias := SnapshotID(target, field.Name)
					if !slices.ContainsFunc(s.Types, func(t Snapshot) bool { return t.ID == alias }) {
						s.Types = append(s.Types, Snapshot{ID: alias, Name: field.Name, Layout: target, Alias: true})
					}
					name = prefix + alias
				}
				out.WriteString(" " + name)
				// Anonymous scalar fields use their original Go name as the JSON key.
				key, options, hasOptions := strings.Cut(field.Tag.Get("json"), ",")
				if embedded.Kind() != reflect.Struct && key == "" && name != field.Name {
					key = field.Name
					if hasOptions {
						key += "," + options
					}
					tag = "json:" + strconv.Quote(key) + " " + tag
				}
			}
			if tag != "" {
				out.WriteString(" " + strconv.Quote(tag))
			}
			out.WriteByte(';')
		}
		out.WriteString(" }")
		return out.String()
	default:
		return t.Kind().String()
	}
}

// Describe fetches an allowed call's typed metadata from the pinned target.
func (t Target) Describe(ctx context.Context, symbol string) (*Signature, error) {
	client, err := t.open(ctx)
	if err != nil {
		return nil, err
	}
	defer client.close()
	reply, err := client.exchange(request{Version: version, Op: "signature", Symbol: symbol})
	if err != nil {
		if reply.Error == "unsupported operation" {
			return nil, fmt.Errorf("upgrade the attached Go Remote listener to use typed calls")
		}
		return nil, targetExchangeError(ctx, err)
	}
	if reply.Signature == nil {
		return nil, fmt.Errorf("missing call signature")
	}
	return reply.Signature, nil
}
