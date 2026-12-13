package omnison_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/herlanai/omnison"
)

type envelope struct {
	Labels      map[string]string     `json:"labels"`
	Scores      map[string]float32    `json:"scores,omitempty"`
	Events      map[string][]*message `json:"events,omitzero"`
	Temperature float64               `json:"temperature"`
}

func TestMapRoundTrip(t *testing.T) {
	v := envelope{
		Labels:      map[string]string{"\n": "a", "云": "<>&", "\"": "\\", "": "empty"},
		Scores:      map[string]float32{"pi": math.Pi, "low": math.SmallestNonzeroFloat32},
		Events:      map[string][]*message{"a": {nil, {"user", "message"}}, "b": {}, "c": nil},
		Temperature: math.MaxFloat64,
	}
	for i := range 100 {
		v.Labels[strconv.Itoa(i)] = "value"
	}
	for _, value := range []envelope{{}, {Labels: map[string]string{}, Scores: map[string]float32{}, Events: map[string][]*message{}}, v} {
		compareEncode(t, value)
		wire, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var want, got envelope
		if err := json.Unmarshal(wire, &want); err != nil {
			t.Fatal(err)
		}
		if err := omnison.UnmarshalStrict(wire, &got); err != nil {
			t.Fatal(err)
		}
		clear(wire)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
}

func TestMapMergeAndErrors(t *testing.T) {
	for _, s := range []string{
		`{"labels":{"x":null,"old":"a","old":"b","\u2601":"\n"}}`,
		`{"labels":null,"scores":null,"events":null}`,
		`{"events":{"x":[{"content":"a"}],"x":[{}],"y":null}}`,
		`{"scores":{"a":1e-5,"b":null,"c":-0.5E+2}}`,
	} {
		initial := func() envelope {
			return envelope{Labels: map[string]string{"x": "initial", "keep": "keep"}, Scores: map[string]float32{"b": 5}}
		}
		got, want := initial(), initial()
		if err := json.Unmarshal([]byte(s), &want); err != nil {
			t.Fatal(err)
		}
		if err := omnison.UnmarshalStrict([]byte(s), &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %+v %v, want %+v", s, got, err, want)
		}
	}
	for _, s := range []string{
		`{"labels":[]}`, `{"labels":{"x":1}}`, `{"labels":{"a":}}`, `{"labels":{"a":"b",}}`,
		`{"labels":{"a" "x"}}`, `{"labels":{"a":"x" "b":"y"}}`, `{"scores":{"x":1e40}}`,
		`{"events":{"x":[{"unknown":true}]}}`, "{\"labels\":{\"\xff\":\"x\"}}",
	} {
		if err := omnison.UnmarshalStrict([]byte(s), new(envelope)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestFloatBoundaries(t *testing.T) {
	for _, x := range []float64{0, math.Copysign(0, -1), 1e-6, math.Nextafter(1e-6, 0), 1e-7, 1e-9, 1e-10, 1e21, math.Nextafter(1e21, 0), math.SmallestNonzeroFloat64, math.MaxFloat64} {
		compareEncode(t, x)
		if x <= math.MaxFloat32 {
			compareEncode(t, float32(x))
		}
	}
	for _, s := range []string{"", "01", "-01", "1.", "1.e2", ".5", "1e", "-", "1e+-2", "1e-", "1e1000", "+1", "NaN", "Infinity", "0x1p1", "1_0", "--0"} {
		if err := omnison.UnmarshalStrict([]byte(s), new(float64)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	for _, x := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		for _, v := range []any{envelope{Temperature: x}, []map[string]float64{{"bad": x}}, struct{ X float64 }{x}} {
			var unsupported *json.UnsupportedValueError
			if b, err := omnison.Marshal(v); b != nil || !errors.As(err, &unsupported) {
				t.Fatalf("%q: %v", b, err)
			}
			start := make([]byte, 3, 1024)
			copy(start, "abc")
			if b, err := omnison.Append(start, v); string(b) != "abc" || !errors.As(err, &unsupported) {
				t.Fatalf("%q: %v", b, err)
			}
		}
	}
}

func TestRecordStrings(t *testing.T) {
	a := message{"user", "a\n\"" + strings.Repeat("x", 128)}
	b := message{"user", a.Content + "suffix"}
	for _, count := range []int{2, 30, 300} {
		v := []message{a, a, b, a}
		for i := range count {
			v = append(v, message{"user", strconv.Itoa(i) + a.Content})
		}
		raw, _ := json.Marshal(v)
		var got []message
		if err := omnison.UnmarshalStrict(raw, &got); err != nil {
			t.Fatal(err)
		}
		clear(raw)
		if !reflect.DeepEqual(got, v) {
			t.Fatal("retained or confused unequal record strings")
		}
	}
	prefix, _ := json.Marshal(a)
	for _, bad := range []string{`{"role":"user"0}`, `{"role":"user\x"}`, "{\"role\":\"user\xff\"}"} {
		raw := []byte("[" + string(prefix) + "," + bad + "]")
		if err := omnison.UnmarshalStrict(raw, new([]message)); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestLargeBufferOwnership(t *testing.T) {
	for _, n := range []int{4, 64, 300} {
		v := make([]message, n)
		for i := range v {
			v[i] = message{"assistant", strings.Repeat(strconv.Itoa(i), 1200)}
		}
		want, _ := json.Marshal(v)
		b, err := omnison.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		v[0].Content = strings.Repeat("y", 20000)
		compareEncode(t, v)
		if !bytes.Equal(b, want) {
			t.Fatal("returned output aliases scratch")
		}
		prefix := make([]byte, 3, len(want)+32)
		copy(prefix, "abc")
		if out, err := omnison.Append(prefix, v); err != nil || !bytes.Equal(out[:3], []byte("abc")) {
			t.Fatal(err)
		}
	}
}

func FuzzEnvelope(f *testing.F) {
	for _, s := range []string{`{"labels":{"key":"value"},"temperature":1e-9}`, `{"events":{"a":[{"role":"user"},null]}}`, `{"scores":{"e":2.718}}`} {
		f.Add([]byte(s), uint64(1))
	}
	f.Fuzz(func(t *testing.T, b []byte, bits uint64) {
		x := math.Float64frombits(bits)
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			compareEncode(t, x)
		}
		y := math.Float32frombits(uint32(bits))
		if !math.IsNaN(float64(y)) && !math.IsInf(float64(y), 0) {
			compareEncode(t, y)
		}
		var got, want envelope
		err, ref := omnison.Unmarshal(b, &got), json.Unmarshal(b, &want)
		if (err == nil) != (ref == nil) || err == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: %v vs %v, %+v vs %+v", b, err, ref, got, want)
		}
	})
}

type mutatingHook struct{}

func (*mutatingHook) UnmarshalJSON(data []byte) error {
	// Detect accidental sharing of the immutable input with user code.
	data[0] = '!'
	return nil
}

func TestStrictString(t *testing.T) {
	for _, raw := range []string{`{"model":"x","messages":[{"role":"user","content":"hi\n\u2601"}]}`, `{"limit":42}`, "null", "", "{}x", `{"bad":3}`, "{\"model\":\"\xff\"}"} {
		var got, want request
		err := omnison.UnmarshalStrictString(raw, &got)
		ref := omnison.UnmarshalStrict([]byte(raw), &want)
		if (err == nil) != (ref == nil) || err == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: %v vs %v", raw, err, ref)
		}
	}
	raw := strings.Repeat("1", 8)
	if err := omnison.UnmarshalStrictString(raw, new(mutatingHook)); err != nil || raw != "11111111" {
		t.Fatal(raw, err)
	}
	var v envelope
	if err := omnison.UnmarshalStrictString(`{"temperature":0.75,"labels":{"a":"test"}}`, &v); err != nil || v.Labels["a"] != "test" || v.Temperature != 0.75 {
		t.Fatal(v, err)
	}
}

func TestDistinctOwnedStrings(t *testing.T) {
	for _, n := range []int{100, 900, 4500, 8100, 9000} {
		want := make([]message, 40)
		for i := range want {
			want[i] = message{Role: strconv.Itoa(i), Content: strings.Repeat("x", n) + strconv.Itoa(i)}
		}
		raw, _ := json.Marshal(want)
		var got []message
		if err := omnison.UnmarshalStrict(raw, &got); err != nil {
			t.Fatal(err)
		}
		clear(raw)
		if !reflect.DeepEqual(got, want) {
			t.Fatal("lost distinct strings", n)
		}
	}
}
