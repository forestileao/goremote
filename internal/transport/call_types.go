package transport

import (
	"context"
	"encoding"
	"encoding/json"
	"reflect"
)

var (
	contextType = reflect.TypeFor[context.Context]()
	errorType   = reflect.TypeFor[error]()
	jsonCodecs  = [...]reflect.Type{
		reflect.TypeFor[json.Marshaler](),
		reflect.TypeFor[json.Unmarshaler](),
		reflect.TypeFor[encoding.TextMarshaler](),
		reflect.TypeFor[encoding.TextUnmarshaler](),
	}
)

func prepareTarget(fn any) (callTarget, bool) {
	value := reflect.ValueOf(fn)
	if value.Kind() != reflect.Func || value.IsNil() || value.Type().IsVariadic() {
		return callTarget{}, false
	}
	signature := value.Type()
	target := callTarget{fn: value}
	seen := make(map[reflect.Type]bool)
	for i := range signature.NumIn() {
		input := signature.In(i)
		if i == 0 && input == contextType {
			target.hasContext = true
		} else if plainJSON(input, seen, maxResponse) {
			target.args = append(target.args, input)
		} else {
			return callTarget{}, false
		}
	}
	clear(seen)
	for i := range signature.NumOut() {
		output := signature.Out(i)
		if i == signature.NumOut()-1 && output == errorType {
			target.hasError = true
		} else if !plainJSON(output, seen, ^uintptr(0)) {
			return callTarget{}, false
		}
	}
	return target, true
}

func plainJSON(t reflect.Type, seen map[reflect.Type]bool, maxSize uintptr) bool {
	if t.Size() > maxSize {
		return false
	}
	if seen[t] {
		return true
	}
	seen[t] = true
	for _, codec := range jsonCodecs {
		if t.Implements(codec) || reflect.PointerTo(t).Implements(codec) {
			return false
		}
	}
	switch t.Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	case reflect.Pointer, reflect.Array, reflect.Slice:
		return plainJSON(t.Elem(), seen, maxSize)
	case reflect.Map:
		return t.Key().Kind() == reflect.String && plainJSON(t.Key(), seen, maxSize) && plainJSON(t.Elem(), seen, maxSize)
	case reflect.Struct:
		for field := range t.Fields() {
			if !snapshotField(field) {
				continue
			}
			if !plainJSON(field.Type, seen, maxSize) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
