package omnison

import (
	"bytes"
	"reflect"
	"strings"
	"sync"
)

// Index plain string collections before binding. Only offsets enter the pool,
// so neither the input nor the destination stays reachable through it.
type span struct{ start, end int }

// A 64-bit worker can index up to 8,192 pairs with one 256 KiB buffer.
// Larger collections fall back to the streaming parser.
type spans [16384]span

var spanPool = sync.Pool{New: func() any { return new(spans) }}

// stringObject starts after '{'. On a miss, the ordinary parser resumes
// at the same byte with the destination unchanged.
func (d *decoder) stringObject(v reflect.Value) bool {
	b, j := d.b, d.i
	buf := spanPool.Get().(*spans)
	defer spanPool.Put(buf)
	for n := 0; n < len(buf); n += 2 {
		if j >= len(b) || b[j] != '"' {
			return false
		}
		k := plainEnd(b, j+1)
		if len(b)-k < 3 || b[k] != '"' || b[k+1] != ':' || b[k+2] != '"' {
			return false
		}
		z := plainEnd(b, k+3)
		if len(b)-z < 2 || b[z] != '"' {
			return false
		}
		buf[n], buf[n+1] = span{j + 1, k}, span{k + 3, z}
		j = z + 2
		if b[z+1] == ',' {
			continue
		}
		if b[z+1] != '}' {
			return false
		}
		target := v.Addr().Interface().(*map[string]string)
		m := *target
		if m == nil {
			m = make(map[string]string, n/2+1)
			*target = m
		}
		for i := 0; i <= n; i += 2 {
			key, val := buf[i], buf[i+1]
			if d.shared != "" {
				m[d.shared[key.start:key.end]] = d.shared[val.start:val.end]
			} else {
				m[string(b[key.start:key.end])] = string(b[val.start:val.end])
			}
		}
		d.i = j
		return true
	}
	return false
}

// stringArray recognizes compact arrays of string records in field order.
// Match a repeated field including both quotes before reusing its value.
func (d *decoder) stringArray(elem *plan, v reflect.Value) bool {
	b, j := d.b, d.i
	buf := spanPool.Get().(*spans)
	defer spanPool.Put(buf)
	width := len(elem.fields)
	n := 0
	var sizes [2]int
	for n <= len(buf)-width && j < len(b) && b[j] == '{' {
		j++
	column:
		for col := range elem.fields {
			if col > 0 {
				if j == len(b) || b[j] != ',' {
					return false
				}
				j++
			}
			prefix := elem.fields[col].prefix
			if !bytes.HasPrefix(b[j:], []byte(prefix)) {
				return false
			}
			j += len(prefix)
			if j == len(b) || b[j] != '"' {
				return false
			}
			// Check the last two rows for repeated or alternating values.
			for back := width; back <= 2*width && n >= back; back += width {
				last := buf[n-back]
				if bytes.HasPrefix(b[j:], b[last.start-1:last.end+1]) {
					buf[n] = last
					n++
					j += last.end - last.start + 2
					continue column
				}
			}
			k := plainEnd(b, j+1)
			if k == len(b) || b[k] != '"' {
				return false
			}
			buf[n] = span{j + 1, k}
			if size := k - j - 1; size <= maxTextBlock {
				sizes[blockClass(size)] += size
			}
			n++
			j = k + 1
		}
		if len(b)-j < 2 || b[j] != '}' {
			return false
		}
		j += 2
		if b[j-1] == ',' {
			continue
		}
		if b[j-1] != ']' {
			return false
		}
		d.i = j
		d.bindStrings(elem, v, buf[:n], sizes)
		return true
	}
	return false
}

func (d *decoder) bindStrings(elem *plan, v reflect.Value, items []span, sizes [2]int) {
	width := len(elem.fields)
	count := len(items) / width
	if count > v.Cap() {
		v.Grow(count - v.Len())
	}
	v.SetLen(count)
	var blocks [2]strings.Builder
	for i := 0; i < count; i++ {
		row := v.Index(i)
		for k, f := range elem.fields {
			pos := i*width + k
			s := items[pos]
			size := s.end - s.start
			var value string
			switch {
			case d.shared != "":
				value = d.shared[s.start:s.end]
			case i > 1 && s == items[pos-2*width]:
				value = v.Index(i - 2).Field(f.index).String()
			case i > 0 && s == items[pos-width]:
				value = v.Index(i - 1).Field(f.index).String()
			case size > maxTextBlock:
				value = string(d.b[s.start:s.end])
			default:
				class := blockClass(size)
				block := &blocks[class]
				if block.Cap()-block.Len() < size {
					block.Reset()
					block.Grow(min(sizes[class], blockLimit[class]))
				}
				at := block.Len()
				block.Write(d.b[s.start:s.end])
				value = block.String()[at:]
				sizes[class] -= size
			}
			row.Field(f.index).SetString(value)
		}
	}
}

// Keep short labels separate so they never retain a long text block.
const maxTextBlock = 128 << 10

var blockLimit = [2]int{16 << 10, maxTextBlock}

func blockClass(size int) int {
	if size >= 1024 {
		return 1
	}
	return 0
}
