package omnic

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Unmarshal reads one complete JSON value. Unknown object fields are ignored.
// As with UnmarshalStrict, discard the destination after an error.
func Unmarshal(data []byte, dst any) error {
	return decode(data, dst, false)
}

// UnmarshalStrict rejects invalid UTF-8, unknown struct fields and trailing data.
// Strings and byte slices remain valid after the input buffer is reused.
func UnmarshalStrict(data []byte, dst any) error {
	return decode(data, dst, true)
}

type decoder struct {
	b      []byte
	i      int
	strict bool
	shared string
}

func decode(data []byte, dst any, strict bool) error {
	v := reflect.ValueOf(dst)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return &json.InvalidUnmarshalError{Type: reflect.TypeOf(dst)}
	}
	v = v.Elem()
	p := lookup(v.Type())
	d := decoder{b: data, strict: strict}
	if p == nil {
		if !strict {
			return json.Unmarshal(data, dst)
		}
		if !utf8.Valid(data) {
			return errors.New("omnic: invalid UTF-8")
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil {
			return err
		}
		d.i = int(dec.InputOffset())
	} else {
		// One owned copy amortizes the cost of many small strings. Don't
		// retain large request bodies through a single short substring.
		if p.dynamic && len(data) <= 16<<10 {
			d.shared = string(data)
		}
		d.space()
		if err := d.value(p, v); err != nil {
			return err
		}
	}
	d.space()
	if d.i != len(data) {
		return d.fail("trailing data")
	}
	return nil
}

func (d *decoder) fail(msg string) error {
	return fmt.Errorf("omnic: %s at byte %d", msg, d.i+1)
}

func (d *decoder) space() {
	for d.i < len(d.b) {
		switch d.b[d.i] {
		case ' ', '\n', '\r', '\t':
			d.i++
		default:
			return
		}
	}
}

func (d *decoder) take(c byte) bool {
	if d.i == len(d.b) || d.b[d.i] != c {
		return false
	}
	d.i++
	return true
}

func (d *decoder) value(p *plan, v reflect.Value) error {
	if d.i >= len(d.b) {
		return d.fail("expected value")
	}
	if d.b[d.i] == 'n' && bytes.HasPrefix(d.b[d.i:], []byte("null")) {
		d.i += 4
		if p.kind == reflect.Pointer || p.kind == reflect.Slice {
			v.SetZero()
		}
		return nil
	}
	switch p.kind {
	case reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		return d.value(p.elem, v.Elem())
	case reflect.Struct:
		return d.object(p, v)
	case reflect.Slice:
		return d.array(p.elem, v)
	case reflect.String:
		s, err := d.str()
		if err != nil {
			return err
		}
		v.SetString(s)
	case reflect.Bool:
		switch {
		case bytes.HasPrefix(d.b[d.i:], []byte("true")):
			v.SetBool(true)
			d.i += 4
		case bytes.HasPrefix(d.b[d.i:], []byte("false")):
			v.SetBool(false)
			d.i += 5
		default:
			return d.fail("expected boolean")
		}
	default:
		return d.integer(p.kind, v)
	}
	return nil
}

func (d *decoder) integer(k reflect.Kind, v reflect.Value) error {
	start := d.i
	d.take('-')
	if d.i == len(d.b) || d.b[d.i]-'0' > 9 {
		return d.fail("expected integer")
	}
	if !d.take('0') {
		for d.i < len(d.b) && d.b[d.i]-'0' <= 9 {
			d.i++
		}
	}
	if k >= reflect.Int && k <= reflect.Int64 {
		x, err := strconv.ParseInt(string(d.b[start:d.i]), 10, v.Type().Bits())
		if err != nil {
			return err
		}
		v.SetInt(x)
	} else {
		x, err := strconv.ParseUint(string(d.b[start:d.i]), 10, v.Type().Bits())
		if err != nil {
			return err
		}
		v.SetUint(x)
	}
	return nil
}

func (d *decoder) object(p *plan, v reflect.Value) error {
	if !d.take('{') {
		return d.fail("expected object")
	}
	d.space()
	if d.take('}') {
		return nil
	}
	for n := 0; ; n++ {
		var f *field
		// In declaration order the quoted key and colon can be consumed together.
		if n < len(p.fields) && bytes.HasPrefix(d.b[d.i:], []byte(p.fields[n].prefix)) {
			f = &p.fields[n]
			d.i += len(f.prefix)
		} else {
			key, err := d.str()
			if err != nil {
				return err
			}
			d.space()
			if !d.take(':') {
				return d.fail("expected ':'")
			}
			f = p.find(key)
			if f == nil && d.strict {
				return fmt.Errorf("omnic: unknown field %q at byte %d", key, d.i)
			}
		}
		d.space()
		if f == nil {
			dec := json.NewDecoder(bytes.NewReader(d.b[d.i:]))
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return err
			}
			d.i += int(dec.InputOffset())
		} else if f.value.kind == reflect.String && d.i < len(d.b) && d.b[d.i] == '"' {
			s, err := d.str()
			if err != nil {
				return err
			}
			v.Field(f.index).SetString(s)
		} else if err := d.value(f.value, v.Field(f.index)); err != nil {
			return err
		}
		d.space()
		if d.take('}') {
			return nil
		}
		if !d.take(',') {
			return d.fail("expected ',' or '}'")
		}
		d.space()
	}
}

func (p *plan) find(key string) *field {
	var folded *field
	for i := range p.fields {
		f := &p.fields[i]
		if f.name == key {
			return f
		}
		if folded == nil && strings.EqualFold(f.name, key) {
			folded = f
		}
	}
	return folded
}

func (d *decoder) array(elem *plan, v reflect.Value) error {
	if !d.take('[') {
		return d.fail("expected array")
	}
	d.space()
	if d.take(']') {
		v.Set(reflect.MakeSlice(v.Type(), 0, 0))
		return nil
	}
	start := d.i
	for i := 0; ; i++ {
		if i == v.Cap() {
			grow := 1
			if i == 1 && v.Type().Elem().Size() <= 128 {
				// Use the first element as a bounded size hint for repeated records.
				grow = min(32, max(1, (len(d.b)-d.i)/(d.i-start)))
			}
			v.Grow(grow)
		}
		if i >= v.Len() {
			v.SetLen(i + 1)
		}
		if err := d.value(elem, v.Index(i)); err != nil {
			return err
		}
		d.space()
		if d.take(']') {
			v.SetLen(i + 1)
			return nil
		}
		if !d.take(',') {
			return d.fail("expected ',' or ']'")
		}
		d.space()
	}
}

func (d *decoder) str() (string, error) {
	if !d.take('"') {
		return "", d.fail("expected string")
	}
	start := d.i
	for i := start; i < len(d.b); {
		if len(d.b)-i >= 8 {
			mask := special(binary.LittleEndian.Uint64(d.b[i:]))
			if mask == 0 {
				i += 8
				continue
			}
			i += bits.TrailingZeros64(mask) / 8
		}
		c := d.b[i]
		if c == '"' {
			d.i = i + 1
			if d.shared != "" {
				return d.shared[start:i], nil
			}
			return string(d.b[start:i]), nil
		}
		if c == '\\' || c < ' ' {
			return d.unescape(start, i)
		}
		if c >= utf8.RuneSelf {
			_, n := utf8.DecodeRune(d.b[i:])
			if n == 1 {
				return d.unescape(start, i)
			}
			i += n
			continue
		}
		i++
	}
	return "", d.fail("unterminated string")
}
