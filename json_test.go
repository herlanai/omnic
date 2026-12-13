package omnison_test

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/herlanai/omnison"
)

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type request struct {
	Model    string    `json:"model"`
	Messages []message `json:"messages"`
	Stream   bool      `json:"stream"`
	Limit    *uint16   `json:"limit,omitempty"`
	Offset   int64     `json:"offset,omitzero"`
	Internal string    `json:"-"`
}

func compareEncode(t *testing.T, v any) {
	t.Helper()
	want, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	got, err := omnison.Marshal(v)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("Marshal(%T) = %q, %v, want %q", v, got, err, want)
	}
	buf := make([]byte, 1, len(want)+1)
	buf[0] = '!'
	got, err = omnison.Append(buf, v)
	if err != nil || len(got) == 0 || got[0] != '!' || !bytes.Equal(got[1:], want) {
		t.Fatalf("Append(%T) = %q, %v", v, got, err)
	}
}

type custom string

func (c custom) MarshalJSON() ([]byte, error)  { return json.Marshal("custom:" + string(c)) }
func (c *custom) UnmarshalJSON(b []byte) error { *c = custom(strings.ToUpper(string(b))); return nil }

func TestEncode(t *testing.T) {
	type node struct {
		ID   int   `json:"id,omitzero"`
		Next *node `json:"next,omitempty"`
	}
	limit := uint16(42)
	for _, v := range []any{
		nil, (*request)(nil), struct{}{}, request{Internal: "secret"},
		&request{"云", []message{{"user", "hello"}, {"assistant", "\x00\t\r\n\b\f\u2028\u2029<>&\"\\\xff"}}, true, &limit, math.MinInt64, "secret"},
		[]string{}, []string(nil), []uint64{0, math.MaxUint64}, uintptr(123), []byte("hi"),
		custom("test"), map[string]string{"z": "\u2028", "a": "<>&"}, &node{Next: &node{ID: 3}},
		struct {
			ID int `json:"id,string"`
		}{42},
		struct {
			V []string `json:"v,omitzero"`
			W []string `json:"w,omitempty"`
		}{[]string{}, []string{}},
		struct {
			Name string `json:"a&b"`
		}{"value"},
	} {
		compareEncode(t, v)
	}
	for _, v := range []any{math.NaN(), json.RawMessage("{"), make(chan int)} {
		if _, err := omnison.Marshal(v); err == nil {
			t.Fatalf("accepted %T", v)
		}
		if b, err := omnison.Append([]byte("start"), v); err == nil || string(b) != "start" {
			t.Fatalf("Append error: %q, %v", b, err)
		}
	}
}

func TestEveryStringByte(t *testing.T) {
	for i := range 16 {
		for c := range 256 {
			s := strings.Repeat("A", i) + string([]byte{byte(c)}) + "ABCDEFGH"
			compareEncode(t, s)
			b, _ := json.Marshal(s)
			var got, want string
			if err := json.Unmarshal(b, &want); err != nil {
				t.Fatal(err)
			}
			if err := omnison.UnmarshalStrict(b, &got); err != nil || got != want {
				t.Fatalf("%q: got %q, %v", b, got, err)
			}
		}
	}
}

func TestDecode(t *testing.T) {
	for _, s := range []string{
		`null`, `{}`, `{"messages":[]}`, `{"model":null,"messages":null,"stream":null}`,
		`{"model":"a","model":"b","messages":[{},null],"offset":-9223372036854775808,"limit":65535}`,
		" \t{\"STREAM\" : true, \"mo\\u0064el\":\"云\\n\\ud83d\\ude80\", \"messages\":[{\"content\":\"\\ud800\"}]}\r\n",
		`{"messages":[{"role":"user","content":"abc"}],"limit":null,"offset":0}`,
	} {
		initial := func() *request {
			l := uint16(10)
			return &request{"old", []message{{"old", "first"}, {"old", "second"}}, true, &l, 2, "hidden"}
		}
		got, want := initial(), initial()
		if err := json.Unmarshal([]byte(s), &want); err != nil {
			t.Fatal(err)
		}
		if err := omnison.UnmarshalStrict([]byte(s), &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %#v, %v, want %#v", s, got, err, want)
		}
	}
	var c custom
	if err := omnison.UnmarshalStrict([]byte(`"hi"`), &c); err != nil || c != `"HI"` {
		t.Fatal(c, err)
	}
	for _, v := range []any{nil, request{}, (*request)(nil)} {
		if err := omnison.UnmarshalStrict([]byte("{}"), v); err == nil {
			t.Fatalf("accepted %T", v)
		}
	}
}

func TestReject(t *testing.T) {
	for _, s := range []string{
		"", " \r\n", "{}\x00", "{}true", "null null", "{]", "[]", `{"model":`, `{"model":"\x"}`, `{"model":"abc\`,
		"{\"model\":\"\xff\"}", "{\"model\":\"a\nb\"}", `{"model":"a",}`, `{"model" "a"}`, `{"stream":1}`, `{"stream":truex}`,
		`{"messages":[{},]}`, `{"messages":[{}{ }]}`, `{"limit":65536}`, `{"limit":-1}`, `{"limit":01}`, `{"offset":+1}`,
		`{"offset":-}`, `{"offset":1e1}`, `{"offset":9223372036854775808}`, `{"messages":[{"name":"x"}]}`, `{"internal":"hidden"}`,
	} {
		if err := omnison.UnmarshalStrict([]byte(s), new(request)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	var r request
	if err := omnison.Unmarshal([]byte(`{"skip":[{"a":1}],"stream":true}`), &r); err != nil || !r.Stream {
		t.Fatal(r, err)
	}
}

func TestOwnership(t *testing.T) {
	type entry struct {
		ID   json.Number     `json:"id"`
		Data json.RawMessage `json:"data"`
	}
	raw := []byte(`{"id":9007199254740993,"data":{"x":3}}`)
	var e entry
	if err := omnison.UnmarshalStrict(raw, &e); err != nil {
		t.Fatal(err)
	}
	clear(raw)
	if e.ID.String() != "9007199254740993" || string(e.Data) != `{"x":3}` {
		t.Fatal(e)
	}
	for _, s := range []string{`{"unknown":1}`, `{"data":{]}`, `{}0`} {
		if omnison.UnmarshalStrict([]byte(s), &e) == nil {
			t.Errorf("accepted %s", s)
		}
	}
	for _, n := range []int{10, 20 << 10, 80 << 10} {
		want := request{Model: "cloud", Messages: []message{{"user", strings.Repeat("x", n)}}}
		b, _ := json.Marshal(want)
		var got *request
		if err := omnison.UnmarshalStrict(b, &got); err != nil {
			t.Fatal(err)
		}
		clear(b)
		if !reflect.DeepEqual(&want, got) {
			t.Fatal("retained input")
		}
		first, _ := omnison.Marshal(got)
		_, _ = omnison.Marshal(request{Model: "other"})
		wire, _ := json.Marshal(want)
		if !bytes.Equal(first, wire) {
			t.Fatal("pooled output was overwritten")
		}
	}
}

func TestConcurrent(t *testing.T) {
	type batch struct{ Items []request }
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				v := batch{[]request{{Model: "chat"}}}
				b, err := omnison.Marshal(v)
				var got batch
				if err != nil || omnison.UnmarshalStrict(b, &got) != nil || !reflect.DeepEqual(got, v) {
					t.Errorf("bad round trip: %q", b)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func FuzzJSON(f *testing.F) {
	for _, s := range []string{`{}`, `{"model":"x","messages":[{"role":"user","content":"你好"}],"stream":true}`, `{"limit":0,"offset":-1}`, `{"unknown":3}`, `{"model":"\uD800"}`, "{\"model\":\"\xff\"}"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		compareEncode(t, string(b))
		var got, want request
		err := omnison.Unmarshal(b, &got)
		ref := json.Unmarshal(b, &want)
		if (err == nil) != (ref == nil) || err == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("loose: %v vs %v, %#v vs %#v", err, ref, got, want)
		}
		got, want = request{}, request{}
		d := json.NewDecoder(bytes.NewReader(b))
		d.DisallowUnknownFields()
		ok := utf8.Valid(b) && d.Decode(&want) == nil && d.Decode(new(json.RawMessage)) == io.EOF
		err = omnison.UnmarshalStrict(b, &got)
		if (err == nil) != ok || err == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("strict: %v vs %t, %#v vs %#v", err, ok, got, want)
		}
	})
}

func TestStringDecoding(t *testing.T) {
	for _, raw := range []string{
		`"\uD800\uDC00\uDBFF\uDFFF"`, `"\uDC00\ud800\u0041"`,
		`"a\/b\\c\n\r\t\b\f\"云"`, `"\u12"`, `"\ud800\uZZZZ"`,
		"\"\\n\xff\"", "\"\\u0001\n\"", "\"\\nunterminated", "\"\\n\\",
	} {
		b := []byte(raw)
		var got, want string
		ref := json.Unmarshal(b, &want)
		err := omnison.Unmarshal(b, &got)
		if (err == nil) != (ref == nil) || err == nil && got != want {
			t.Errorf("Unmarshal(%q) = %q, %v, want %q, %v", b, got, err, want, ref)
		}
		err = omnison.UnmarshalStrict(b, &got)
		if (err == nil) != (utf8.Valid(b) && ref == nil) || err == nil && got != want {
			t.Errorf("UnmarshalStrict(%q) = %q, %v", b, got, err)
		}
	}
}
