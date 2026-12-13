package omnison

import (
	"bufio"
	"errors"
	"io"
	"math"
	"sync"
)

// LineEncoder writes one compact JSON value and a newline per call. Multiple
// goroutines can share one encoder. Their write order is unspecified.
type LineEncoder struct {
	w   io.Writer
	mu  sync.Mutex
	err error
}

func NewLineEncoder(w io.Writer) *LineEncoder {
	return &LineEncoder{w: w}
}

// Encode prepares records concurrently and serializes writes. After an I/O
// error the stream may contain a partial record, so subsequent writes stop.
func (e *LineEncoder) Encode(v any) error {
	buf := scratch.Get().(*[]byte)
	b, err := Append((*buf)[:0], v)
	if err == nil {
		b = append(b, '\n')
		err = e.write(b)
	}
	release(buf, b)
	return err
}

func (e *LineEncoder) write(b []byte) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.err == nil {
		n, err := e.w.Write(b)
		if n != len(b) && err == nil {
			err = io.ErrShortWrite
		}
		e.err = err
	}
	return e.err
}

// ErrLineTooLong ends decoding when a record exceeds the configured limit.
var ErrLineTooLong = errors.New("omnison: JSON line exceeds size limit")

// LineDecoder reads newline-delimited JSON. Decode calls on one decoder are
// serialized, including custom decoding methods. Do not reenter the decoder.
type LineDecoder struct {
	scan  *bufio.Scanner
	limit int
	mu    sync.Mutex
	err   error
}

// NewLineDecoder accepts LF and CRLF, with an optional final newline.
// maxBytes excludes the line ending and defaults to 1 MiB when non-positive.
func NewLineDecoder(r io.Reader, maxBytes int) *LineDecoder {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	scan := bufio.NewScanner(r)
	size := min(maxBytes, math.MaxInt-2) + 2
	scan.Buffer(make([]byte, min(4096, size)), size)
	return &LineDecoder{scan: scan, limit: maxBytes}
}

// Decode strictly decodes one line. Empty or malformed lines produce an error
// but allow reading the next record. Size and I/O errors are terminal.
func (d *LineDecoder) Decode(dst any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	if !d.scan.Scan() {
		d.err = d.scan.Err()
		switch d.err {
		case nil:
			d.err = io.EOF
		case bufio.ErrTooLong:
			d.err = ErrLineTooLong
		}
		return d.err
	}
	if len(d.scan.Bytes()) > d.limit {
		d.err = ErrLineTooLong
		return d.err
	}
	return UnmarshalStrict(d.scan.Bytes(), dst)
}
