package omnison

import (
	"encoding/binary"
	"encoding/json"
	"unicode/utf8"
)

const (
	ones uint64 = 0x0101010101010101
	high uint64 = 0x8080808080808080
)

// Subtraction may also flag a byte after a match, so only the first set
// high bit (in little-endian order) identifies a reliable byte position.
func zeroMask(x uint64) uint64 { return (x - ones) &^ x }

func special(x uint64) uint64 {
	return (x | (x - 0x20*ones) | zeroMask(x^('"'*ones)) | zeroMask(x^('\\'*ones))) & high
}

func escapeMask(x uint64) uint64 {
	// Mask off the bit distinguishing '"' from '&', and '<' from '>'.
	return (x | (x - 0x20*ones) | zeroMask((x&^(4*ones))^('"'*ones)) |
		zeroMask((x&^(2*ones))^('<'*ones)) | zeroMask(x^('\\'*ones))) & high
}

const hex = "0123456789abcdef"

func appendString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	return appendQuotedBody(dst, s)
}

var escapes = func() [128]string {
	var table [128]string
	for c := range 32 {
		table[c] = `\u00` + string(hex[c>>4]) + string(hex[c&15])
	}
	table['"'], table['\\'] = `\"`, `\\`
	table['\n'], table['\r'], table['\t'], table['\b'], table['\f'] = `\n`, `\r`, `\t`, `\b`, `\f`
	table['<'], table['>'], table['&'] = `\u003c`, `\u003e`, `\u0026`
	return table
}()

// The opening quote may already be part of a precomputed field prefix.
func appendQuotedBody(dst []byte, s string) []byte {
	i := 0
	for ; i+8 <= len(s); i += 8 {
		if escapeMask(binary.LittleEndian.Uint64([]byte(s[i:i+8]))) != 0 {
			return appendEscaped(dst, s, i)
		}
	}
	for ; i < len(s); i++ {
		if c := s[i]; c >= utf8.RuneSelf || escapes[c] != "" {
			return appendEscaped(dst, s, i)
		}
	}
	return append(append(dst, s...), '"')
}

func appendEscaped(dst []byte, s string, i int) []byte {
	start := 0
	for i < len(s) {
		c := s[i]
		if c >= utf8.RuneSelf {
			r, n := utf8.DecodeRuneInString(s[i:])
			if n == 1 {
				// Go versions differ in how they spell the replacement rune.
				tail, _ := json.Marshal(s[i:])
				return append(append(dst, s[start:i]...), tail[1:]...)
			}
			if r == '\u2028' || r == '\u2029' {
				dst = append(dst, s[start:i]...)
				dst = append(dst, '\\', 'u', '2', '0', '2', hex[r&15])
				start = i + n
			}
			i += n
			continue
		}
		i++
		if escapes[c] == "" {
			continue
		}
		dst = append(dst, s[start:i-1]...)
		dst = append(dst, escapes[c]...)
		start = i
	}
	return append(append(dst, s[start:]...), '"')
}
