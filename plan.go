// Package omnic encodes JSON and binds JSON requests to Go values.
package omnic

import (
	"encoding"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
)

// Plans are immutable after publication. An unsupported subtree sends the
// entire value to encoding/json before we write to either destination.
type plan struct {
	kind   reflect.Kind
	fields []field
	elem   *plan
	// Estimated capacity for fixed-shape values. Collections use a scratch buffer.
	size         int
	dynamic      bool
	fixedKeys    bool
	stringMap    bool
	stringFields bool
	records      bool
}

type field struct {
	name, prefix, literal string
	index                 int
	value                 *plan
	empty, zero           bool
}

// A bounded table keeps common lookups to one atomic load. The slot is
// just a hint. Always compare the full type, and resolve collisions via plans.
type entry struct {
	typ  reflect.Type
	once sync.Once
	plan *plan
}

var recent [256]atomic.Pointer[entry]
var plans sync.Map // reflect.Type -> *entry

func lookup(t reflect.Type) *plan {
	slot := &recent[(uintptr(reflect.ValueOf(t).UnsafePointer())>>5)&255]
	if e := slot.Load(); e != nil && e.typ == t {
		return e.plan
	}
	return loadPlan(t, slot)
}

func loadPlan(t reflect.Type, slot *atomic.Pointer[entry]) *plan {
	v, ok := plans.Load(t)
	if !ok {
		v, _ = plans.LoadOrStore(t, &entry{typ: t})
	}
	e := v.(*entry)
	// A burst of first requests compiles a type only once. Never evict a
	// colliding entry: competing readers would keep writing the same cache line.
	e.once.Do(func() {
		e.plan = compile(t, make(map[reflect.Type]*plan))
		slot.CompareAndSwap(nil, e)
	})
	return e.plan
}

var hooks = []reflect.Type{
	reflect.TypeFor[json.Marshaler](), reflect.TypeFor[json.Unmarshaler](),
	reflect.TypeFor[encoding.TextMarshaler](), reflect.TypeFor[encoding.TextUnmarshaler](),
	reflect.TypeFor[interface{ IsZero() bool }](),
}

func compile(t reflect.Type, seen map[reflect.Type]*plan) *plan {
	if p, ok := seen[t]; ok {
		return p // nil while visiting, including recursive types
	}
	if t == reflect.TypeFor[json.Number]() {
		return nil
	}
	for _, hook := range hooks {
		if t.Implements(hook) || reflect.PointerTo(t).Implements(hook) {
			return nil
		}
	}
	seen[t] = nil
	p := &plan{kind: t.Kind(), size: 16}
	switch p.kind {
	case reflect.String:
		p.size = 8
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
	case reflect.Float32, reflect.Float64:
	case reflect.Map:
		if t.Key() != reflect.TypeFor[string]() {
			return nil
		}
		p.elem = compile(t.Elem(), seen)
		if p.elem == nil {
			return nil
		}
		p.stringMap = t == reflect.TypeFor[map[string]string]()
		p.dynamic = true
	case reflect.Pointer, reflect.Slice:
		// Byte slices have base64 semantics. Named pointer types need special handling.
		if p.kind == reflect.Slice && t.Elem().Kind() == reflect.Uint8 || p.kind == reflect.Pointer && t.Name() != "" {
			return nil
		}
		p.elem = compile(t.Elem(), seen)
		if p.elem == nil {
			return nil
		}
		p.dynamic = p.kind == reflect.Slice || p.elem.dynamic
		p.records = p.elem.records || p.kind == reflect.Slice && p.elem.kind == reflect.Struct
		p.size = p.elem.size
	case reflect.Struct:
		names := make(map[string]bool)
		p.size = 2
		p.fixedKeys = true
		p.stringFields = true
		for i := range t.NumField() {
			sf := t.Field(i)
			tag := sf.Tag.Get("json")
			if tag == "-" {
				continue
			}
			if sf.Anonymous {
				return nil
			}
			if !sf.IsExported() {
				continue
			}
			name, opts, _ := strings.Cut(tag, ",")
			if name == "" {
				name = sf.Name
			}
			// Leave unusual tag names and field conflicts to the standard library.
			if strings.ContainsAny(name, "\\\"'\x60") || strings.IndexFunc(name, func(r rune) bool { return r < ' ' || r >= 127 }) >= 0 || names[name] {
				return nil
			}
			names[name] = true
			f := field{name: name, index: i, value: compile(sf.Type, seen)}
			if f.value == nil {
				return nil
			}
			for opt := range strings.SplitSeq(opts, ",") {
				switch opt {
				case "omitempty":
					f.empty = true
				case "omitzero":
					f.zero = true
				case "string":
					return nil
				}
			}
			f.prefix = string(append(appendString(nil, name), ':'))
			p.fixedKeys = p.fixedKeys && !f.empty && !f.zero
			if p.fixedKeys {
				sep := ","
				if len(p.fields) == 0 {
					sep = "{"
				}
				f.literal = sep + f.prefix
				if f.value.kind == reflect.String {
					f.literal += "\""
				}
			}
			p.stringFields = p.stringFields && f.value.kind == reflect.String
			p.fields = append(p.fields, f)
			p.dynamic = p.dynamic || f.value.dynamic
			p.records = p.records || f.value.records
			p.size = min(4096, p.size+len(f.prefix)+1+f.value.size)
		}
		p.fixedKeys = p.fixedKeys && len(p.fields) > 0
		p.stringFields = p.stringFields && len(p.fields) > 0
	default:
		return nil
	}
	seen[t] = p
	return p
}
