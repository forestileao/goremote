package shell

import (
	"go/types"
	"reflect"
	"sync"

	"github.com/goplus/ixgo"
)

// iXGo recompiles submissions and allocates new reflected method receivers.
// Keep the receiver type of an existing declaration usable in later frames.
// shortcut: method sets come from the first reflected receiver, refresh them if iXGo supports adding methods to live values.
type sessionTypes struct {
	ixgo.Loader
	mu      sync.Mutex
	forward map[string]reflect.Type
	reverse map[reflect.Type]types.Type
}

func (s *sessionTypes) LookupReflect(t types.Type) (reflect.Type, bool) {
	if named, ok := t.(*types.Named); ok {
		obj := named.Obj()
		if pkg := obj.Pkg(); pkg != nil && pkg.Path() == "main" && obj.Parent() == pkg.Scope() && named.TypeArgs().Len() == 0 {
			s.mu.Lock()
			rt, ok := s.forward[obj.Name()]
			if ok {
				s.reverse[rt] = t
			}
			s.mu.Unlock()
			if ok {
				return rt, true
			}
		}
	}
	return s.Loader.LookupReflect(t)
}

func (s *sessionTypes) LookupTypes(rt reflect.Type) (types.Type, bool) {
	s.mu.Lock()
	t, ok := s.reverse[rt]
	s.mu.Unlock()
	if ok {
		return t, true
	}
	return s.Loader.LookupTypes(rt)
}

func (s *sessionTypes) remember(interp *ixgo.Interp) {
	if interp == nil {
		return
	}
	for _, name := range interp.MainPkg().Pkg.Scope().Names() {
		obj, ok := interp.MainPkg().Pkg.Scope().Lookup(name).(*types.TypeName)
		if !ok {
			continue
		}
		named, ok := obj.Type().(*types.Named)
		if !ok || named.TypeParams().Len() != 0 || named.NumMethods() == 0 {
			continue
		}
		if rt, ok := interp.GetType(name); ok {
			s.mu.Lock()
			s.forward[name] = rt
			s.reverse[rt] = named
			s.mu.Unlock()
		}
	}
}
