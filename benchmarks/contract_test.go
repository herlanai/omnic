package benchmarks

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/bytedance/sonic"
)

// TestContracts records observable differences for the selected configurations.
// Only Omnison is under test here. The other libraries serve as comparison data.
func TestContracts(t *testing.T) {
	t.Logf("Sonic native implementation = %v", sonic.APIKind == sonic.UseSonicJSON)
	for _, tc := range fixtures() {
		b, err := json.Marshal(tc.v)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s %d bytes", tc.name, len(b))
	}
	type entry struct {
		ID   json.Number     `json:"id"`
		Data json.RawMessage `json:"data"`
	}
	type tagged struct {
		Text string `json:"text"`
		Zero int    `json:"zero,omitzero"`
	}
	for _, c := range codecs {
		if c.name == "Std" {
			continue
		}
		check := func(label string, ok bool) {
			t.Logf("%s %s %t", c.name, label, ok)
			if c.name == "Omnison" && !ok {
				t.Errorf("Omnison failed %s", label)
			}
		}
		check("nested_unknown", c.decode([]byte(`{"messages":[{"unknown":1}]}`), new(chat)) != nil)
		check("trailing", c.decode([]byte(`{"id":"x"}{}`), new(payload)) != nil)
		check("nul", c.decode([]byte("{}\x00"), new(payload)) != nil)
		check("utf8", c.decode([]byte("{\"id\":\"\xff\"}"), new(payload)) != nil)
		check("comma", c.decode([]byte(`{"id":"x",}`), new(payload)) != nil)
		var dst payload
		key := []byte(`{"\u0069d":"value"}`)
		err := c.decode(key, &dst)
		clear(key)
		check("escaped_key_and_owned", err == nil && dst.ID == "value")
		var record entry
		raw := []byte(`{"id":9007199254740993,"data":{"x":3}}`)
		err = c.decode(raw, &record)
		clear(raw)
		check("number_and_raw", err == nil && record.ID.String() == "9007199254740993" && string(record.Data) == `{"x":3}`)
		for _, tc := range []struct {
			name string
			v    any
		}{
			{"omitzero", tagged{Text: "OK"}},
			{"sort_html", map[string]string{"z": "\u2028\u2029", "a": "<>&"}},
		} {
			b, err := c.encode(tc.v)
			ref, _ := json.Marshal(tc.v)
			check(tc.name, err == nil && bytes.Equal(b, ref))
		}
	}
}
