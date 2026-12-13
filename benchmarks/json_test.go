package benchmarks

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bytedance/sonic"
	"github.com/herlanai/omnison"
	jsoniter "github.com/json-iterator/go"
	segment "github.com/segmentio/encoding/json"
)

// Same types and content as omniflux/benchmarks.
type payload struct {
	ID string `json:"id"`
}
type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type chat struct {
	Model    string    `json:"model"`
	Messages []message `json:"messages"`
	Stream   bool      `json:"stream"`
}

func conversation() chat {
	c := chat{Model: "example-model", Stream: true}
	for range 32 {
		c.Messages = append(c.Messages, message{"user", "Describe the Go HTTP request lifecycle, including headers, deadlines and request cancellation."})
	}
	return c
}

func multilingual() chat {
	c := chat{Model: "示例", Stream: true}
	for range 8 {
		c.Messages = append(c.Messages, message{"user", "请解释 \"HTTP\" 请求的生命周期。\n包含 <header>、超时与取消 🚀"})
	}
	return c
}

type decoder func([]byte, any) error

func checked(fn decoder) decoder {
	return func(b []byte, v any) error {
		if !utf8.Valid(b) {
			return errors.New("invalid UTF-8")
		}
		return fn(b, v)
	}
}

func strictStd(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if err := d.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

func fluxSegment(b []byte, v any) error {
	flags := segment.DisallowUnknownFields
	if len(b) <= 16<<10 {
		b = bytes.Clone(b)
		flags |= segment.DontCopyString
	}
	rest, err := segment.Parse(b, v, flags)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return errors.New("trailing data")
	}
	return nil
}

var iter = jsoniter.Config{EscapeHTML: true, SortMapKeys: true, ValidateJsonRawMessage: true, DisallowUnknownFields: true}.Froze()
var sonicStd = sonic.Config{EscapeHTML: true, SortMapKeys: true, CompactMarshaler: true, CopyString: true, ValidateString: true, DisallowUnknownFields: true}.Froze()

var codecs = []struct {
	name   string
	encode func(any) ([]byte, error)
	decode decoder
}{
	{"Omnison", omnison.Marshal, omnison.UnmarshalStrict},
	{"Segment", segment.Marshal, checked(fluxSegment)},
	{"Jsoniter", iter.Marshal, checked(iter.Unmarshal)},
	{"Sonic", sonicStd.Marshal, checked(sonicStd.Unmarshal)},
	{"Std", json.Marshal, checked(strictStd)},
}

var appenders = []struct {
	name string
	fn   func([]byte, any) ([]byte, error)
}{
	{"Omnison", omnison.Append},
	{"Segment", func(b []byte, v any) ([]byte, error) {
		return segment.Append(b, v, segment.EscapeHTML|segment.SortMapKeys)
	}},
}

// Include schemas outside the optimized struct path and requests above the
// 16 KiB string-sharing threshold. Use exact binary fractions for floats.
type mixed struct {
	Model       string            `json:"model"`
	Temperature float64           `json:"temperature"`
	Headers     map[string]string `json:"headers"`
	Tokens      int               `json:"tokens"`
}

func fixtures() []struct {
	name string
	v    any
	dst  func() any
} {
	varied := conversation()
	for i := range varied.Messages {
		m := &varied.Messages[i]
		if i%2 != 0 {
			m.Role = "assistant"
		}
		m.Content = "Turn " + strconv.Itoa(i) + ": " + m.Content + strings.Repeat(" detail", i%7)
	}
	longVaried := chat{Model: varied.Model, Stream: true, Messages: append([]message(nil), varied.Messages...)}
	for i := range longVaried.Messages {
		longVaried.Messages[i].Content = strings.Repeat(longVaried.Messages[i].Content, 20)
	}
	large := conversation()
	for i := range large.Messages {
		large.Messages[i].Content = strings.Repeat(large.Messages[i].Content, 24)
	}
	return []struct {
		name string
		v    any
		dst  func() any
	}{
		{"Small", payload{"42"}, func() any { return new(payload) }},
		{"Chat", conversation(), func() any { return new(chat) }},
		{"Varied", varied, func() any { return new(chat) }},
		{"Multilingual", multilingual(), func() any { return new(chat) }},
		{"Mixed", mixed{"model-1", 0.75, map[string]string{"zone": "east", "locale": "zh-CN", "agent": "example"}, 1024}, func() any { return new(mixed) }},
		{"Large", large, func() any { return new(chat) }},
		{"LargeVaried", longVaried, func() any { return new(chat) }},
	}
}

func BenchmarkJSON(b *testing.B) {
	for _, tc := range fixtures() {
		wire, err := json.Marshal(tc.v)
		if err != nil {
			b.Fatal(err)
		}
		for _, c := range codecs {
			b.Run(tc.name+"/Encode/"+c.name, func(b *testing.B) {
				if got, err := c.encode(tc.v); err != nil || !bytes.Equal(got, wire) {
					b.Fatal(err, string(got))
				}
				b.ReportAllocs()
				b.SetBytes(int64(len(wire)))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if _, err := c.encode(tc.v); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
		runDecode := func(mode, name string, decode decoder) {
			b.Run(tc.name+"/"+mode+"/"+name, func(b *testing.B) {
				dst := tc.dst()
				if err := decode(wire, dst); err != nil || !reflect.DeepEqual(reflect.ValueOf(dst).Elem().Interface(), tc.v) {
					b.Fatal(err, dst)
				}
				b.ReportAllocs()
				b.SetBytes(int64(len(wire)))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if err := decode(wire, tc.dst()); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
		for _, c := range codecs {
			runDecode("Strict", c.name, c.decode)
		}
		runDecode("Decode", "Omnison", omnison.Unmarshal)
		runDecode("Decode", "Segment", segment.Unmarshal)
		runDecode("Decode", "Sonic", sonic.Unmarshal)
		runDecode("Decode", "Jsoniter", jsoniter.Unmarshal)

		for _, ap := range appenders {
			b.Run(tc.name+"/Append/"+ap.name, func(b *testing.B) {
				dst := make([]byte, 0, len(wire))
				if got, err := ap.fn(dst, tc.v); err != nil || !bytes.Equal(got, wire) {
					b.Fatal(err)
				}
				b.ReportAllocs()
				b.SetBytes(int64(len(wire)))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if _, err := ap.fn(dst, tc.v); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
