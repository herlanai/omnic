package omnison

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestPlainEnd(t *testing.T) {
	// Put each possible byte in each vector lane, with an unaligned start.
	for _, start := range []int{0, 1, 7, 15} {
		b := bytes.Repeat([]byte{'a'}, start+207)
		for pos := start; pos < len(b); pos++ {
			for x := 0; x < 256; x++ {
				b[pos] = byte(x)
				want := len(b)
				if x < ' ' || x >= 128 || x == '"' || x == '\\' {
					want = pos
				}
				if got := plainEnd(b, start); got != want {
					t.Fatalf("start %d pos %d byte %x got %d want %d", start, pos, x, got, want)
				}
			}
			b[pos] = 'a'
		}
		for n := 0; n < 208; n++ {
			if got := plainEnd(b[:start+n], start); got != start+n {
				t.Fatalf("length %d ended at %d", n, got)
			}
		}
	}
}

type stringRow struct {
	A      string `json:"a"`
	B      string `json:"b"`
	Ignore string `json:"-"`
}

func TestIndexedCollections(t *testing.T) {
	for _, n := range []int{40, len(spans{}) / 2, len(spans{})/2 + 1} {
		in := make([]stringRow, n)
		m := make(map[string]string, n)
		for i := range n {
			s := strconv.Itoa(i)
			in[i] = stringRow{A: []string{"云", "bee"}[i%2], B: s}
			m[s] = in[i].A
		}
		checkIndexed(t, in)
		checkIndexed(t, m)
	}
	large := strings.Repeat("文", 3000)
	checkIndexed(t, []stringRow{{A: large}, {B: "abc"}, {A: large}, {A: large, B: "abc"}})
}

func checkIndexed[T any](t *testing.T, in T) {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var a, b T
	if err := UnmarshalStrict(raw, &a); err != nil {
		t.Fatal(err)
	}
	if err := UnmarshalStrictString(string(raw), &b); err != nil {
		t.Fatal(err)
	}
	clear(raw)
	if !reflect.DeepEqual(a, in) || !reflect.DeepEqual(b, in) {
		t.Fatalf("bad indexed decode of %T", in)
	}
}

func TestIndexedFallback(t *testing.T) {
	prefix := "[" + strings.Repeat(`{"a":"hello","b":"world"},`, 12)
	for _, end := range []string{
		`{"a":"hello","b":"world"}]`, `{"a":"hello","b":"x\n"}]`, `{"b":"x","A":"u"}]`,
		`{"a":"hello","b":null}]`, `{"a":"x", "b":"y"}]`, `{}]`, `null]`, `{"a":"hello","b":"world"} ]`,
	} {
		b := []byte(prefix + end)
		var got, want [16]stringRow
		for i := range got {
			got[i] = stringRow{"orig", "orig", "keep"}
		}
		want = got
		g, w := got[:1], want[:1]
		if err := json.Unmarshal(b, &w); err != nil {
			t.Fatal(err)
		}
		if err := UnmarshalStrict(b, &g); err != nil || !reflect.DeepEqual(g, w) {
			t.Fatal(end, g, w, err)
		}
	}
	for _, end := range []string{`{"a":"hello"X"b":"world"}]`, `{"a":"hello","b":"world"x}]`, `{"a":"x","b":"z","extra":"!"}]`, `{"a":"hello","b":"world"}x]`, `{"a":"x","b":"y"},]`, `{"a":"x","b":"` + "\xff" + `"}]`} {
		if err := UnmarshalStrict([]byte(prefix+end), new([]stringRow)); err == nil {
			t.Fatalf("accepted %q", end)
		}
	}
	m := map[string]string{"keep": "v"}
	if err := UnmarshalStrict([]byte(`{"new":"a","new":"b"}`), &m); err != nil || m["keep"] != "v" || m["new"] != "b" {
		t.Fatal(m, err)
	}
}

func FuzzStringRows(f *testing.F) {
	f.Add([]byte("[" + strings.Repeat(`{"a":"one","b":"two"},`, 10) + `{"a":"x","b":"y"}]`))
	f.Add([]byte(`[{"a":"` + strings.Repeat("x", 190) + `","b":"\u2665"}]`))
	f.Fuzz(func(t *testing.T, b []byte) {
		var got, want []stringRow
		err, ref := Unmarshal(b, &got), json.Unmarshal(b, &want)
		if (err == nil) != (ref == nil) || err == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("input %q got %v,%v want %v,%v", b, got, err, want, ref)
		}
	})
}

func TestRecordBlockBoundaries(t *testing.T) {
	var rows []stringRow
	for _, n := range []int{0, 1023, 1024, 1025, 16384, 1 << 16, 1 << 16, 128 << 10, 128<<10 + 1} {
		rows = append(rows, stringRow{A: strconv.Itoa(len(rows)), B: strings.Repeat("z", n)})
	}
	checkIndexed(t, rows)
}

func TestConcurrentIndexedDecode(t *testing.T) {
	for worker := range 16 {
		t.Run(strconv.Itoa(worker), func(t *testing.T) {
			t.Parallel()
			text := strings.Repeat(strconv.Itoa(worker), 1200)
			rows := []stringRow{{A: "a", B: text}, {A: "b", B: text + "!"}, {A: "a", B: text}}
			for range 25 {
				checkIndexed(t, rows)
				checkIndexed(t, map[string]string{"tag": text, "lang": "中文"})
			}
		})
	}
}
