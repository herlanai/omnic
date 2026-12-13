package omnison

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
	"unsafe"
)

// Unmarshal reads one complete JSON value. Unknown object fields are ignored.
// As with UnmarshalStrict, discard the destination after an error.
func Unmarshal(data []byte, dst any) error {
	return decode(data, dst, false, "")
}

// UnmarshalStrict rejects invalid UTF-8, unknown struct fields and trailing data.
// Strings and byte slices remain valid after the input buffer is reused.
func UnmarshalStrict(data []byte, dst any) error {
	return decode(data, dst, true, "")
}

// UnmarshalStrictString applies UnmarshalStrict to immutable input. Plain string
// fields may retain the entire source. Prefer UnmarshalStrict for pooled bytes
// or when a short field may outlive a large document.
func UnmarshalStrictString(data string, dst any) error {
	return decode(nil, dst, true, data)
}

// Above this size the shared scanner and collection paths dominate.
const smallObjectLimit = 128

type decoder struct {
	b       []byte
	i       int
	strict  bool
	records recordCache
	shared  string
	arena   strings.Builder
}

func decode(data []byte, dst any, strict bool, source string) error {
	v := reflect.ValueOf(dst)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return &json.InvalidUnmarshalError{Type: reflect.TypeOf(dst)}
	}
	v = v.Elem()
	p := lookup(v.Type())
	if source != "" {
		if p == nil {
			// Custom methods must never receive a writable view into a string.
			data = []byte(source)
		} else {
			// The native parser only reads data and never exposes this slice.
			data = unsafe.Slice(unsafe.StringData(source), len(source))
		}
	}
	d := decoder{b: data, strict: strict, shared: source}
	if p == nil {
		if !strict {
			return json.Unmarshal(data, dst)
		}
		if !utf8.Valid(data) {
			return errors.New("omnison: invalid UTF-8")
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil {
			return err
		}
		d.i = int(dec.InputOffset())
	} else if len(data) <= smallObjectLimit && p.kind == reflect.Struct && !p.dynamic && len(data) > 0 && data[0] == '{' {
		if err := d.smallObject(p, v); err != nil {
			return err
		}
	} else {
		if p.records && len(data) >= 128 {
			d.records.active = true
		} else if source == "" && p.dynamic && len(data) <= 16<<10 {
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
	return fmt.Errorf("omnison: %s at byte %d", msg, d.i+1)
}

func (d *decoder) space() {
	for d.i < len(d.b) && d.b[d.i] <= ' ' {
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
		if p.kind == reflect.Pointer || p.kind == reflect.Slice || p.kind == reflect.Map {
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
	case reflect.Map:
		return d.mapping(p, v)
	case reflect.Struct:
		return d.object(p, v, 0)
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
		return d.number(p.kind, v)
	}
	return nil
}

func (d *decoder) number(k reflect.Kind, v reflect.Value) error {
	start := d.i
	d.take('-')
	if !d.take('0') && !d.digits() {
		return d.fail("expected number")
	}
	if k == reflect.Float32 || k == reflect.Float64 {
		if d.take('.') && !d.digits() {
			return d.fail("missing fraction")
		}
		if d.take('e') || d.take('E') {
			if !d.take('-') {
				d.take('+')
			}
			if !d.digits() {
				return d.fail("missing exponent")
			}
		}
		x, err := strconv.ParseFloat(string(d.b[start:d.i]), v.Type().Bits())
		if err != nil {
			return err
		}
		v.SetFloat(x)
		return nil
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

// smallObject consumes complete field literals, including the separator.
// On a layout mismatch, resume the normal parser at the next separator.
func (d *decoder) smallObject(p *plan, v reflect.Value) error {
	for n := range p.fields {
		f := &p.fields[n]
		if !bytes.HasPrefix(d.b[d.i:], []byte(f.literal)) {
			return d.object(p, v, n)
		}
		d.i += len(f.literal)
		if f.value.kind == reflect.String {
			s, err := d.stringBody()
			if err != nil {
				return err
			}
			v.Field(f.index).SetString(s)
		} else {
			d.space()
			if err := d.value(f.value, v.Field(f.index)); err != nil {
				return err
			}
		}
		if d.take('}') {
			return nil
		}
	}
	return d.object(p, v, len(p.fields))
}

// n is the number of fields already consumed. The cursor points to
// the opening brace for n == 0, or just past the last value otherwise.
func (d *decoder) object(p *plan, v reflect.Value, n int) error {
	if n == 0 {
		if !d.take('{') {
			return d.fail("expected object")
		}
		d.space()
		if d.take('}') {
			return nil
		}
	}
	for ; ; n++ {
		if n > 0 {
			d.space()
			if d.take('}') {
				return nil
			}
			if !d.take(',') {
				return d.fail("expected ',' or '}'")
			}
			d.space()
		}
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
				return fmt.Errorf("omnison: unknown field %q at byte %d", key, d.i)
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
			var s string
			var err error
			if d.records.active {
				s, err = d.fieldString(f.index)
			} else {
				s, err = d.str()
			}
			if err != nil {
				return err
			}
			v.Field(f.index).SetString(s)
		} else if err := d.value(f.value, v.Field(f.index)); err != nil {
			return err
		}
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
	if elem.stringFields && len(d.b)-d.i >= 128 && d.stringArray(elem, v) {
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
	return d.stringBody()
}

// The opening quote has already been consumed. For tails shorter than
// one machine word, scan ASCII inline and delegate UTF-8 to plainEnd.
func (d *decoder) stringBody() (string, error) {
	start := d.i
	i := start
	if len(d.b)-i < 8 {
		for i < len(d.b) {
			c := d.b[i]
			if c >= utf8.RuneSelf {
				i = plainEnd(d.b, i)
				break
			}
			if c < ' ' || c == '"' || c == '\\' {
				break
			}
			i++
		}
	} else {
		i = plainEnd(d.b, start)
	}
	if i == len(d.b) {
		return "", d.fail("unterminated string")
	}
	if d.b[i] != '"' {
		return d.unescape(start, i)
	}
	d.i = i + 1
	if d.shared != "" {
		return d.shared[start:i], nil
	}
	return d.ownString(start, i), nil
}

// plainEnd stops at a closing quote or the first byte needing special handling.
func plainEnd(b []byte, start int) int {
	i := start
	if len(b)-i >= 128 && special(binary.LittleEndian.Uint64(b[i:])) == 0 {
		i += 8
		i += asciiBlocks(b[i:])
	}
	for i < len(b) {
		if len(b)-i >= 8 {
			mask := special(binary.LittleEndian.Uint64(b[i:]))
			if mask == 0 {
				i += 8
				continue
			}
			i += bits.TrailingZeros64(mask) / 8
		}
		c := b[i]
		if c == '"' || c == '\\' || c < ' ' {
			break
		}
		if c >= utf8.RuneSelf {
			_, n := utf8.DecodeRune(b[i:])
			if n == 1 {
				break
			}
			i += n
		} else {
			i++
		}
	}
	return i
}

func (d *decoder) digits() bool {
	start := d.i
	for d.i < len(d.b) && d.b[d.i]-'0' <= 9 {
		d.i++
	}
	return d.i > start
}

// Cache only within this document. An entry includes both quotes, so a
// successful byte comparison proves the entire token was already validated.
// Collisions just replace the hint. Byte inputs are copied before reuse.
type recordCache struct {
	misses  int
	active  bool
	compact bool
	fields  [4]struct {
		start, end int
		value      string
	}
}

func (d *decoder) fieldString(index int) (string, error) {
	r := &d.records
	e := &r.fields[index%len(r.fields)]
	if e.end > e.start && bytes.HasPrefix(d.b[d.i:], d.b[e.start:e.end]) {
		r.misses = 0
		d.i += e.end - e.start
		return e.value, nil
	}
	// Consecutive misses switch the rest of the document to compact storage.
	r.misses++
	if r.misses == len(r.fields) {
		r.active = false
		r.compact = true
		return d.str()
	}
	start := d.i
	s, err := d.str()
	if err == nil {
		e.start, e.end, e.value = start, d.i, s
	}
	return s, err
}

// Pack distinct plain strings into bounded blocks. Builder.String returns an
// immutable prefix. Reset drops a full block without overwriting prior values.
func (d *decoder) ownString(start, end int) string {
	n := end - start
	if !d.records.compact || n > 8<<10 || n == 0 {
		return string(d.b[start:end])
	}
	if d.arena.Cap()-d.arena.Len() < n {
		size := 16 << 10
		if d.arena.Cap() == 0 && len(d.b) <= 16<<10 {
			size = max(4096, n)
		}
		d.arena.Reset()
		d.arena.Grow(min(size, len(d.b)-start))
	}
	at := d.arena.Len()
	d.arena.Write(d.b[start:end])
	return d.arena.String()[at:]
}
