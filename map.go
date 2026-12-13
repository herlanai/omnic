package omnison

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
)

type pair struct{ key, value string }

// Collect both strings in a single pass. Small header maps fit on the stack.
func appendStrings(dst []byte, m map[string]string) []byte {
	var local [8]pair
	items := local[:0]
	if len(m) > len(local) {
		items = make([]pair, 0, len(m))
	}
	for k, v := range m {
		items = append(items, pair{k, v})
	}
	slices.SortFunc(items, func(a, b pair) int { return strings.Compare(a.key, b.key) })
	dst = append(dst, '{')
	for i := range items {
		if i != 0 {
			dst = append(dst, ',')
		}
		dst = appendString(dst, items[i].key)
		dst = appendString(append(dst, ':'), items[i].value)
	}
	return append(dst, '}')
}

// The receiver describes the value type. The key type is always string.
func (elem *plan) appendMap(dst []byte, v reflect.Value) ([]byte, error) {
	keys := v.MapKeys()
	slices.SortFunc(keys, func(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) })
	dst = append(dst, '{')
	for i, k := range keys {
		if i != 0 {
			dst = append(dst, ',')
		}
		dst = appendString(dst, k.String())
		var err error
		dst, err = elem.append(append(dst, ':'), v.MapIndex(k))
		if err != nil {
			return nil, err
		}
	}
	return append(dst, '}'), nil
}

func (d *decoder) mapping(p *plan, v reflect.Value) error {
	if !d.take('{') {
		return d.fail("expected object")
	}
	if p.stringMap && d.stringObject(v) {
		return nil
	}
	if v.IsNil() {
		v.Set(reflect.MakeMap(v.Type()))
	}
	d.space()
	if d.take('}') {
		return nil
	}
	var stringsMap map[string]string
	var item reflect.Value
	if p.stringMap {
		stringsMap = v.Interface().(map[string]string)
	} else {
		item = reflect.New(v.Type().Elem()).Elem()
	}
	for {
		key, err := d.str()
		if err != nil {
			return err
		}
		d.space()
		if !d.take(':') {
			return d.fail("expected ':'")
		}
		d.space()
		if stringsMap != nil {
			var s string
			if d.i < len(d.b) && d.b[d.i] == '"' {
				s, err = d.str()
			} else if bytes.HasPrefix(d.b[d.i:], []byte("null")) {
				d.i += 4
			} else {
				return d.fail("expected string or null")
			}
			if err != nil {
				return err
			}
			stringsMap[key] = s
		} else {
			item.SetZero()
			if err := d.value(p.elem, item); err != nil {
				return err
			}
			v.SetMapIndex(reflect.ValueOf(key), item)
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
