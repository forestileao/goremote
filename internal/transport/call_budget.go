package transport

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The native call's own allocations are outside these budgets. They bound the
// work the transport does to decode its arguments and encode its results.
type callBudget struct {
	left   uintptr
	fields map[reflect.Type][]callField
}

func (b *callBudget) take(size uintptr) bool {
	if size > b.left {
		return false
	}
	b.left -= size
	return true
}

type callField struct {
	name   string
	index  []int
	quoted bool
	omit   bool
	zero   bool
	tagged bool
}

func (b *callBudget) jsonFields(t reflect.Type) []callField {
	if fields, ok := b.fields[t]; ok {
		return fields
	}
	fields := []callField{}
	visiting := make(map[reflect.Type]bool)
	var visit func(reflect.Type, []int)
	visit = func(t reflect.Type, path []int) {
		if visiting[t] {
			return
		}
		visiting[t] = true
		defer delete(visiting, t)
		for i := range t.NumField() {
			f := t.Field(i)
			if !snapshotField(f) {
				continue
			}
			base := f.Type
			if base.Kind() == reflect.Pointer {
				base = base.Elem()
			}
			tag, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			if strings.ContainsFunc(tag, func(r rune) bool {
				return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", r)
			}) {
				tag = ""
			}
			index := append(slices.Clone(path), i)
			if f.Anonymous && tag == "" && base.Kind() == reflect.Struct {
				visit(base, index)
				continue
			}
			if !f.IsExported() {
				continue
			}
			name := tag
			if name == "" {
				name = f.Name
			}
			options := strings.Split(opts, ",")
			fields = append(fields, callField{
				name: name, index: index, tagged: tag != "",
				quoted: slices.Contains(options, "string"), omit: slices.Contains(options, "omitempty"),
				zero: slices.Contains(options, "omitzero"),
			})
		}
	}
	visit(t, nil)

	// A shallower field wins. At the same depth exactly one tagged field can
	// take precedence; equally ranked fields are ignored by encoding/json.
	slices.SortStableFunc(fields, func(a, b callField) int {
		if cmp := strings.Compare(a.name, b.name); cmp != 0 {
			return cmp
		}
		if depth := len(a.index) - len(b.index); depth != 0 {
			return depth
		}
		if a.tagged == b.tagged {
			return 0
		}
		if a.tagged {
			return -1
		}
		return 1
	})
	selected := fields[:0]
	for start := 0; start < len(fields); {
		end := start + 1
		for end < len(fields) && fields[start].name == fields[end].name {
			end++
		}
		first := fields[start]
		if end == start+1 || len(first.index) != len(fields[start+1].index) || first.tagged != fields[start+1].tagged {
			selected = append(selected, first)
		}
		start = end
	}
	slices.SortFunc(selected, func(a, b callField) int { return slices.Compare(a.index, b.index) })
	b.fields[t] = selected
	return selected
}

func (b *callBudget) inputField(t reflect.Type, name string) (reflect.Type, bool) {
	switch t.Kind() {
	case reflect.Map:
		return t.Elem(), b.take(uintptr(len(name)) + 64 + t.Key().Size() + t.Elem().Size())
	case reflect.Struct:
		var folded *callField
		for _, field := range b.jsonFields(t) {
			if field.name == name {
				folded = &field
				break
			}
			if folded == nil && strings.EqualFold(field.name, name) {
				folded = &field
			}
		}
		if folded == nil {
			return nil, true
		}
		for _, i := range folded.index {
			if t.Kind() == reflect.Pointer {
				t = t.Elem()
				if !b.take(t.Size()) {
					return nil, false
				}
			}
			t = t.Field(i).Type
		}
		return t, true
	default:
		return nil, true
	}
}

func (b *callBudget) argument(t reflect.Type, data []byte) bool {
	if !b.take(t.Size()) {
		return false
	}
	switch t.Kind() {
	case reflect.String:
		return b.take(uintptr(len(data)))
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Array, reflect.Struct:
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		return b.input(decoder, t)
	default:
		return true
	}
}

func (b *callBudget) input(d *json.Decoder, t reflect.Type) bool {
	token, err := d.Token()
	if err != nil {
		// The decoder below provides the normal input diagnostic.
		return true
	}
	if token == nil {
		return true
	}
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
		if !b.take(t.Size()) {
			return false
		}
	}
	switch token {
	case json.Delim('['):
		for n := 0; d.More(); n++ {
			var elem reflect.Type
			if t != nil {
				switch t.Kind() {
				case reflect.Slice:
					elem = t.Elem()
					if !b.take(elem.Size() * 2) {
						return false
					}
				case reflect.Array:
					if n < t.Len() {
						elem = t.Elem()
					}
				}
			}
			if !b.input(d, elem) {
				return false
			}
		}
		_, _ = d.Token()
	case json.Delim('{'):
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return true
			}
			var field reflect.Type
			if t != nil {
				var ok bool
				field, ok = b.inputField(t, key.(string))
				if !ok {
					return false
				}
			}
			if !b.input(d, field) {
				return false
			}
		}
		_, _ = d.Token()
	default:
		if value, ok := token.(string); ok && t != nil {
			return b.take(uintptr(len(value)))
		}
	}
	return true
}

func (b *callBudget) string(s string, quoted bool) bool {
	if uintptr(len(s)) > b.left || !b.take(2) || quoted && !b.take(4) {
		return false
	}
	for len(s) != 0 {
		r, n := utf8.DecodeRuneInString(s)
		size := uintptr(n)
		switch {
		case strings.ContainsRune("\"\\\b\f\n\r\t", r):
			size = 2
		case r < 32 || r == '<' || r == '>' || r == '&' || r == '\u2028' || r == '\u2029' || (r == utf8.RuneError && n == 1):
			size = 6
		}
		if quoted && size != uintptr(n) {
			size++
		}
		if !b.take(size) {
			return false
		}
		s = s[n:]
	}
	return true
}

func (b *callBudget) output(value reflect.Value, depth int, quoted bool) bool {
	if depth > 10000 {
		return false
	}
	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			return b.take(4)
		}
		return b.output(value.Elem(), depth+1, quoted)
	case reflect.String:
		if value.Type() == reflect.TypeFor[json.Number]() {
			if quoted && !b.take(2) {
				return false
			}
			return b.take(uintptr(max(1, len(value.String()))))
		}
		return b.string(value.String(), quoted)
	case reflect.Bool:
		if quoted && !b.take(2) {
			return false
		}
		if value.Bool() {
			return b.take(4)
		}
		return b.take(5)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if quoted && !b.take(2) {
			return false
		}
		var buf [32]byte
		return b.take(uintptr(len(strconv.AppendInt(buf[:0], value.Int(), 10))))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if quoted && !b.take(2) {
			return false
		}
		var buf [32]byte
		return b.take(uintptr(len(strconv.AppendUint(buf[:0], value.Uint(), 10))))
	case reflect.Float32, reflect.Float64:
		if quoted && !b.take(2) {
			return false
		}
		var buf [32]byte
		f, bits := value.Float(), value.Type().Bits()
		abs, format := math.Abs(f), byte('f')
		if bits == 32 {
			abs = float64(float32(abs))
		}
		if (bits == 64 && (abs < 1e-6 || abs >= 1e21) || bits == 32 && (float32(abs) < 1e-6 || float32(abs) >= 1e21)) && abs != 0 {
			format = 'e'
		}
		number := strconv.AppendFloat(buf[:0], f, format, -1, bits)
		n := len(number)
		if n >= 4 && string(number[n-4:n-1]) == "e-0" {
			n--
		}
		return b.take(uintptr(n))
	case reflect.Slice, reflect.Array:
		if value.Kind() == reflect.Slice {
			if value.IsNil() {
				return b.take(4)
			}
			if value.Type().Elem().Kind() == reflect.Uint8 {
				return b.take(2 + (uintptr(value.Len())+2)/3*4)
			}
		}
		if !b.take(2 + uintptr(max(0, value.Len()-1))) {
			return false
		}
		for i := range value.Len() {
			if !b.output(value.Index(i), depth+1, false) {
				return false
			}
		}
	case reflect.Map:
		if value.IsNil() {
			return b.take(4)
		}
		if !b.take(2 + uintptr(max(0, value.Len()-1))) {
			return false
		}
		for entries := value.MapRange(); entries.Next(); {
			if !b.take(1) || !b.string(entries.Key().String(), false) || !b.output(entries.Value(), depth+1, false) {
				return false
			}
		}
	case reflect.Struct:
		if !b.take(2) {
			return false
		}
		first := true
		for _, field := range b.jsonFields(value.Type()) {
			v, err := value.FieldByIndexErr(field.index)
			if err != nil || field.omit && emptyJSON(v) || field.zero && zeroWithoutMethod(v) {
				continue
			}
			if !first && !b.take(1) {
				return false
			}
			first = false
			if !b.string(field.name, false) || !b.take(1) || !b.output(v, depth+1, field.quoted) {
				return false
			}
		}
	}
	return true
}

func emptyJSON(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return v.Len() == 0
	case reflect.Struct:
		return false
	default:
		return v.IsZero()
	}
}

func zeroWithoutMethod(v reflect.Value) bool {
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return true
	}
	isZero := reflect.TypeFor[interface{ IsZero() bool }]()
	return !v.Type().Implements(isZero) && !reflect.PointerTo(v.Type()).Implements(isZero) && v.IsZero()
}
