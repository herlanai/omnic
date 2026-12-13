package omnison

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Only allocate a builder once a string needs rewriting.
func (d *decoder) unescape(start, i int) (string, error) {
	var s strings.Builder
	s.Grow(min(len(d.b)-start, max(96, i-start+16)))
	for i < len(d.b) {
		c := d.b[i]
		switch {
		case c == '"':
			s.Write(d.b[start:i])
			d.i = i + 1
			return s.String(), nil
		case c < ' ':
			d.i = i
			return "", d.fail("control byte in string")
		case c == '\\':
			s.Write(d.b[start:i])
			d.i = i + 1
			if d.i == len(d.b) {
				return "", d.fail("incomplete escape")
			}
			c = d.b[d.i]
			d.i++
			switch c {
			case '"', '/', '\\':
				s.WriteByte(c)
			case 'b':
				s.WriteByte('\b')
			case 'f':
				s.WriteByte('\f')
			case 'n':
				s.WriteByte('\n')
			case 'r':
				s.WriteByte('\r')
			case 't':
				s.WriteByte('\t')
			case 'u':
				r := hexRune(d.b[d.i:])
				if r < 0 {
					return "", d.fail("invalid Unicode escape")
				}
				d.i += 4
				if r >= 0xd800 && r <= 0xdbff && len(d.b)-d.i >= 6 && d.b[d.i] == '\\' && d.b[d.i+1] == 'u' {
					if lo := hexRune(d.b[d.i+2:]); lo >= 0xdc00 && lo <= 0xdfff {
						r = utf16.DecodeRune(r, lo)
						d.i += 6
					}
				}
				// WriteRune replaces unpaired surrogates with U+FFFD.
				s.WriteRune(r)
			default:
				return "", d.fail("invalid string escape")
			}
			i = d.i
			start = i
		case c >= utf8.RuneSelf:
			_, n := utf8.DecodeRune(d.b[i:])
			if n == 1 {
				if d.strict {
					d.i = i
					return "", d.fail("invalid UTF-8")
				}
				s.Write(d.b[start:i])
				s.WriteRune(utf8.RuneError)
				start = i + 1
			}
			i += n
		default:
			i++
		}
	}
	return "", d.fail("unterminated string")
}

func hexRune(b []byte) rune {
	if len(b) < 4 {
		return -1
	}
	var r rune
	for _, c := range b[:4] {
		r <<= 4
		switch {
		case c >= '0' && c <= '9':
			r |= rune(c - '0')
		case c >= 'A' && c <= 'F':
			r |= rune(c - 'A' + 10)
		case c >= 'a' && c <= 'f':
			r |= rune(c - 'a' + 10)
		default:
			return -1
		}
	}
	return r
}
