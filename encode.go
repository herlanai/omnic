package omnison

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strconv"
	"sync"
)

const maxScratch = 256 << 10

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
		b, err := p.append(make([]byte, 0, p.size), r)
		if err != nil {
			return nil, err
		}
		return b, nil
	}
	buf := scratch.Get().(*[]byte)
	b, err := p.append((*buf)[:0], r)
	if err != nil {
		scratch.Put(buf)
		return nil, err
	}
	if len(b) > maxScratch {
		// Growth has detached b from the pooled backing array. Give the new
		// array to the caller and keep the original small buffer for reuse.
		scratch.Put(buf)
		return b[:len(b):len(b)], nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	release(buf, b)
	return out, nil
}

func release(buf *[]byte, b []byte) {
	if cap(b) <= maxScratch && cap(b) != cap(*buf) {
		*buf = b[:0]
	}
	scratch.Put(buf)
}

// Append appends one JSON value without a newline. The caller owns dst and
// the result. On error the original dst is returned unchanged.
func Append(dst []byte, v any) ([]byte, error) {
	r := reflect.ValueOf(v)
	if !r.IsValid() {
		return append(dst, "null"...), nil
	}
	if p := lookup(r.Type()); p != nil {
		out, err := p.append(dst, r)
		if err != nil {
			return dst, err
		}
		return out, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return dst, err
	}
	return append(dst, b...), nil
}

func (p *plan) append(dst []byte, v reflect.Value) ([]byte, error) {
	if !p.fixedKeys {
		return p.appendValue(dst, v)
	}
	for i := range p.fields {
		f := &p.fields[i]
		dst = append(dst, f.literal...)
		x := v.Field(f.index)
		if f.value.kind == reflect.String {
			dst = appendQuotedBody(dst, x.String())
		} else {
			var err error
			dst, err = f.value.append(dst, x)
			if err != nil {
				return nil, err
			}
		}
	}
	return append(dst, '}'), nil
}

func (p *plan) appendValue(dst []byte, v reflect.Value) ([]byte, error) {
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
			var err error
			dst, err = f.value.append(dst, x)
			if err != nil {
				return nil, err
			}
		}
		return append(dst, '}'), nil
	case reflect.Pointer:
		if v.IsNil() {
			return append(dst, "null"...), nil
		}
		return p.elem.append(dst, v.Elem())
	case reflect.Map:
		if v.IsNil() {
			return append(dst, "null"...), nil
		}
		if p.stringMap {
			return appendStrings(dst, v.Interface().(map[string]string)), nil
		}
		return p.elem.appendMap(dst, v)
	case reflect.Slice:
		if v.IsNil() {
			return append(dst, "null"...), nil
		}
		dst = append(dst, '[')
		start := len(dst)
		n := v.Len()
		for i := range n {
			if i != 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = p.elem.append(dst, v.Index(i))
			if err != nil {
				return nil, err
			}
			// Use the first record to reserve space for a large array.
			// Cap speculation for heterogeneous inputs and include separators.
			if i == 0 && n > 1 && len(dst)-start >= 512 {
				width := min(len(dst)-start+1, 16<<10)
				dst = slices.Grow(dst, min(n-1, (1<<20)/width)*width+1)
			}
		}
		return append(dst, ']'), nil
	case reflect.String:
		return appendString(dst, v.String()), nil
	case reflect.Bool:
		return strconv.AppendBool(dst, v.Bool()), nil
	case reflect.Float32, reflect.Float64:
		return appendFloat(dst, v)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.AppendInt(dst, v.Int(), 10), nil
	default:
		return strconv.AppendUint(dst, v.Uint(), 10), nil
	}
}

func appendFloat(dst []byte, v reflect.Value) ([]byte, error) {
	x, bits := v.Float(), v.Type().Bits()
	if math.IsInf(x, 0) || math.IsNaN(x) {
		return nil, &json.UnsupportedValueError{Value: v, Str: strconv.FormatFloat(x, 'g', -1, bits)}
	}
	a := math.Abs(x)
	small, large := 1e-6, 1e21
	if bits == 32 {
		small, large = float64(float32(small)), float64(float32(large))
	}
	if a == 0 || a >= small && a < large {
		return strconv.AppendFloat(dst, x, 'f', -1, bits), nil
	}
	dst = strconv.AppendFloat(dst, x, 'e', -1, bits)
	// JSON's shortest spelling has no padding in a negative exponent.
	n := len(dst)
	if dst[n-4] == 'e' && dst[n-3] == '-' && dst[n-2] == '0' {
		dst[n-2] = dst[n-1]
		dst = dst[:n-1]
	}
	return dst, nil
}

func empty(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Map, reflect.Slice:
		return v.Len() == 0
	case reflect.Struct:
		return false
	default:
		return v.IsZero()
	}
}
