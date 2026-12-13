package benchmarks

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/herlanai/omnison"
)

// BenchmarkAdaptive covers the size boundaries and inputs that require the
// general parser. Match BenchmarkJSON by allocating a fresh target per call.
func BenchmarkAdaptive(b *testing.B) {
	type record struct {
		ID   string `json:"id"`
		Name string `json:"name,omitempty"`
	}
	for _, n := range []int{11, 14, 15, 16, 32, 64, 127, 128, 129, 1024, 16384, 65536} {
		v := payload{ID: strings.Repeat("x", n-len(`{"id":""}`))}
		wire, err := json.Marshal(v)
		if err != nil || len(wire) != n {
			b.Fatal(n, err)
		}
		b.Run("Bytes"+strconv.Itoa(n), func(b *testing.B) {
			benchStrict(b, wire, func() any { return new(payload) })
		})
	}
	for _, tc := range []struct{ name, data string }{
		{"Pair", `{"id":"42","name":"cloud"}`},
		{"Escaped", `{"id":"42","name":"a\nb"}`},
		{"Reordered", `{"name":"cloud","id":"42"}`},
		{"Unicode", `{"id":"42","name":"中文"}`},
		{"Omitted", `{"id":"42"}`},
	} {
		b.Run(tc.name, func(b *testing.B) {
			benchStrict(b, []byte(tc.data), func() any { return new(record) })
		})
	}
	b.Run("Scalars", func(b *testing.B) {
		type event struct {
			ID    string `json:"id"`
			Count int    `json:"count"`
			OK    bool   `json:"ok"`
		}
		benchStrict(b, []byte(`{"id":"42","count":3,"ok":true}`), func() any { return new(event) })
	})
	b.Run("Map", func(b *testing.B) {
		benchStrict(b, []byte(`{"zone":"east","agent":"go"}`), func() any { return new(map[string]string) })
	})
}

func benchStrict(b *testing.B, wire []byte, dst func() any) {
	want, got := dst(), dst()
	if err := json.Unmarshal(wire, want); err != nil {
		b.Fatal(err)
	}
	if err := omnison.UnmarshalStrict(wire, got); err != nil || !reflect.DeepEqual(got, want) {
		b.Fatalf("decoded %v, %v, want %v", got, err, want)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(wire)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := omnison.UnmarshalStrict(wire, dst()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSmallMapParallel(b *testing.B) {
	raw := []byte(`{"zone":"east","agent":"go"}`)
	b.SetParallelism(8)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			var m map[string]string
			if err := omnison.UnmarshalStrict(raw, &m); err != nil {
				b.Error(err)
				return
			}
		}
	})
}
