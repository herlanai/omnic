package omnison_test

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/herlanai/omnison"
)

type smallEvent struct {
	ID    string `json:"id"`
	Count int    `json:"count,omitempty"`
	OK    bool   `json:"ok,omitzero"`
	Name  string `json:"name,omitempty"`
	Meta  *struct {
		X string `json:"x"`
	} `json:"meta,omitempty"`
}

func checkEvent(t *testing.T, b []byte) {
	t.Helper()
	initial := smallEvent{ID: "prior", Count: 1, OK: true, Name: "original"}
	for _, strict := range []bool{false, true} {
		want, got := initial, initial
		ref := json.NewDecoder(bytes.NewReader(b))
		if strict {
			ref.DisallowUnknownFields()
		}
		ok := (!strict || utf8.Valid(b)) && ref.Decode(&want) == nil && ref.Decode(new(json.RawMessage)) == io.EOF
		raw := bytes.Clone(b)
		decode := omnison.Unmarshal
		if strict {
			decode = omnison.UnmarshalStrict
		}
		err := decode(raw, &got)
		clear(raw)
		if (err == nil) != ok || ok && !reflect.DeepEqual(got, want) {
			t.Fatalf("strict=%t input=%q got %#v, %v want %#v, accepted=%t", strict, b, got, err, want, ok)
		}
		if strict {
			got = initial
			err = omnison.UnmarshalStrictString(string(b), &got)
			if (err == nil) != ok || ok && !reflect.DeepEqual(got, want) {
				t.Fatalf("string input=%q got %#v, %v want %#v, accepted=%t", b, got, err, want, ok)
			}
		}
	}
}

func TestAdaptiveObject(t *testing.T) {
	for _, s := range []string{
		`{}`, `null`, `{"id":"x"}`, `{"id":"x","count":-2,"ok":false,"name":"z","meta":{"x":"value"}}`,
		`{"id":"x", "count" : 3,"ok":true }`, `{"id":"x","name":"omitted"}`,
		`{"id":"x","count":3,"id":"last"}`, `{"id":"x","count":1,"ok":true,"name":"z","meta":null,"name":"end"}`,
		`{"id":"x","count":null,"ok":null,"name":null}`, `{"id":null}`, `{"id":"x","\u006eame":"escaped"}`,
		`{"name":"first","ID":"folded"}`, `{"id":"x","other":[1,2]}`, `{"id":"x","count":1,"ok":true,"name":"z","meta":{"extra":1}}`,
		`{"id":"x","count":01}`, `{"id":"x",}`, `{"id":"x" "count":3}`, `{"id":"x"}{}`, `{"id":"x"}x`, `{"id":"x"`, `{"id":"`,
		`{"id":"a\\b"}`, `{"id":"x\n"}`, `{"id":"a\uD800"}`, `{"id":"x\z"}`, `{"id":"云"}`, `{"id":"🚀"}`,
		"{\"id\":\"a\xff\"}", "{\"id\":\"\x01\"}", "{\"id\":\"abc\"}\n",
	} {
		checkEvent(t, []byte(s))
	}
	for _, n := range []int{9, 10, 11, 13, 14, 15, 16, 63, 64, 65, 127, 128, 129, 130, 1024} {
		checkEvent(t, []byte(`{"id":"`+strings.Repeat("a", n-9)+`"}`))
		m := map[string]string{"id": strings.Repeat("a", n-9)}
		raw, _ := json.Marshal(m)
		var got map[string]string
		if err := omnison.UnmarshalStrict(raw, &got); err != nil {
			t.Fatal(n, err)
		}
		clear(raw)
		if !reflect.DeepEqual(m, got) {
			t.Fatal(n, got)
		}
	}
}

func FuzzAdaptiveObject(f *testing.F) {
	for _, s := range []string{
		`{"id":"42"}`, `{"id":"x","count":2,"ok":false,"name":"\u2601","meta":{"x":"go"}}`,
		`{"id":"x","id":null,"count":3}`, `{"id":"42", "name":"xyz"}`,
		`{"id":"` + strings.Repeat("x", 119) + `"}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(checkEvent)
}
