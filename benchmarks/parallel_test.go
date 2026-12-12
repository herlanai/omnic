package benchmarks

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

// Run the same operations with more runnable callers than processors. Only the
// immutable input is shared. Each decode starts with a fresh destination.
func BenchmarkParallel(b *testing.B) {
	for _, tc := range fixtures() {
		wire, err := json.Marshal(tc.v)
		if err != nil {
			b.Fatal(err)
		}
		for _, ap := range appenders {
			b.Run(tc.name+"/Append/"+ap.name, func(b *testing.B) {
				if out, err := ap.fn(nil, tc.v); err != nil || !bytes.Equal(out, wire) {
					b.Fatal(err, out)
				}
				b.SetBytes(int64(len(wire)))
				b.ReportAllocs()
				b.SetParallelism(8)
				b.ResetTimer()
				b.RunParallel(func(pb *testing.PB) {
					buf := make([]byte, 0, len(wire))
					for pb.Next() {
						if _, err := ap.fn(buf[:0], tc.v); err != nil {
							b.Error(err)
							return
						}
					}
				})
			})
		}
		for _, c := range codecs {
			if c.name == "Std" {
				continue
			}
			b.Run(tc.name+"/Encode/"+c.name, func(b *testing.B) {
				if out, err := c.encode(tc.v); err != nil || !bytes.Equal(out, wire) {
					b.Fatal(err, out)
				}
				b.SetBytes(int64(len(wire)))
				b.ReportAllocs()
				b.SetParallelism(8)
				b.ResetTimer()
				b.RunParallel(func(pb *testing.PB) {
					for pb.Next() {
						if _, err := c.encode(tc.v); err != nil {
							b.Error(err)
							return
						}
					}
				})
			})
			b.Run(tc.name+"/Strict/"+c.name, func(b *testing.B) {
				dst := tc.dst()
				if err := c.decode(wire, dst); err != nil || !reflect.DeepEqual(reflect.ValueOf(dst).Elem().Interface(), tc.v) {
					b.Fatal(err, dst)
				}
				b.SetBytes(int64(len(wire)))
				b.ReportAllocs()
				b.SetParallelism(8)
				b.ResetTimer()
				b.RunParallel(func(pb *testing.PB) {
					for pb.Next() {
						if err := c.decode(wire, tc.dst()); err != nil {
							b.Error(err)
							return
						}
					}
				})
			})
		}
	}
}
