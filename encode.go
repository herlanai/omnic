package omnic

import (
	"encoding/json"
	"reflect"
	"strconv"
	"sync"
)

var scratch = sync.Pool{New: func() any {
	b := make([]byte, 0, 4096)
	return &b
}}

// Marshal returns an owned JSON representation with HTML escaping and sorted map keys.
func Marshal(v any) ([]byte, error) {
	r := reflect.ValueOf(v)
	if !r.IsValid() {
		return []byte("null"), nil
	}
	p := lookup(r.Type())
	if p == nil {
		return json.Marshal(v)
	}
	if !p.dynamic {
		return p.append(make([]byte, 0, p.size), r), nil
	}
	buf := scratch.Get().(*[]byte)
	b := p.append((*buf)[:0], r)
	out := make([]byte, len(b))
	copy(out, b)
	release(buf, b)
	return out, nil
}

func release(buf *[]byte, b []byte) {
	if cap(b) <= 64<<10 {
		if cap(b) != cap(*buf) {
			*buf = b[:0]
		}
		scratch.Put(buf)
	}
}

// Append appends one JSON value without a newline. The caller owns dst and
// the result. On error the original dst is returned unchanged.
func Append(dst []byte, v any) ([]byte, error) {
	r := reflect.ValueOf(v)
	if !r.IsValid() {
		return append(dst, "null"...), nil
	}
	if p := lookup(r.Type()); p != nil {
		return p.append(dst, r), nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return dst, err
	}
	return append(dst, b...), nil
}

func (p *plan) append(dst []byte, v reflect.Value) []byte {
	if p.fixedKeys {
		for i := range p.fields {
			f := &p.fields[i]
			dst = append(dst, f.literal...)
			x := v.Field(f.index)
			if f.value.kind == reflect.String {
				dst = appendQuotedBody(dst, x.String())
			} else {
				dst = f.value.append(dst, x)
			}
		}
		return append(dst, '}')
	}
	return p.appendValue(dst, v)
}

func (p *plan) appendValue(dst []byte, v reflect.Value) []byte {
	switch p.kind {
	case reflect.Struct:
		dst = append(dst, '{')
		start := len(dst)
		for i := range p.fields {
			f := &p.fields[i]
			x := v.Field(f.index)
			if f.zero && x.IsZero() || f.empty && empty(x) {
				continue
			}
			if len(dst) > start {
				dst = append(dst, ',')
			}
			dst = append(dst, f.prefix...)
			dst = f.value.append(dst, x)
		}
		return append(dst, '}')
	case reflect.Pointer:
		if v.IsNil() {
			return append(dst, "null"...)
		}
		return p.elem.append(dst, v.Elem())
	case reflect.Slice:
		if v.IsNil() {
			return append(dst, "null"...)
		}
		dst = append(dst, '[')
		for i := range v.Len() {
			if i != 0 {
				dst = append(dst, ',')
			}
			dst = p.elem.append(dst, v.Index(i))
		}
		return append(dst, ']')
	case reflect.String:
		return appendString(dst, v.String())
	case reflect.Bool:
		return strconv.AppendBool(dst, v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.AppendInt(dst, v.Int(), 10)
	default:
		return strconv.AppendUint(dst, v.Uint(), 10)
	}
}

func empty(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Slice:
		return v.Len() == 0
	case reflect.Struct:
		return false
	default:
		return v.IsZero()
	}
}
