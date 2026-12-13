package omnison_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herlanai/omnison"
)

func TestBatch(t *testing.T) {
	ctx := context.Background()
	values := make([]message, 1003)
	for i := range values {
		values[i] = message{"user", strconv.Itoa(i) + "云\n"}
	}
	for _, workers := range []int{1, 4, 0, 32} {
		wire, err := omnison.MarshalBatch(ctx, values, workers)
		if err != nil {
			t.Fatal(err)
		}
		for i, b := range wire {
			want, _ := json.Marshal(values[i])
			if !bytes.Equal(b, want) {
				t.Fatalf("out of order at %d", i)
			}
		}
		got, err := omnison.UnmarshalBatchStrict[message](ctx, wire, workers)
		if err != nil || !reflect.DeepEqual(got, values) {
			t.Fatal("strict round trip", err)
		}
		wire[37] = []byte(`{"extra":1}`)
		wire[909] = []byte("!")
		got, err = omnison.UnmarshalBatchStrict[message](ctx, wire, workers)
		var be *omnison.BatchError
		if got != nil || !errors.As(err, &be) || be.Index != 37 {
			t.Fatalf("wrong batch error: %v", err)
		}
		if _, err := omnison.UnmarshalBatch[message](ctx, wire, workers); !errors.As(err, &be) || be.Index != 909 {
			t.Fatal(err)
		}
	}
	if got, err := omnison.MarshalBatch[int](ctx, nil, 4); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	_, err := omnison.MarshalBatch(ctx, []any{1, make(chan int)}, 7)
	var unsupported *json.UnsupportedTypeError
	if !errors.As(err, &unsupported) {
		t.Fatal(err)
	}
}

type blockingValue struct {
	started chan<- struct{}
	release <-chan struct{}
	active  *atomic.Int32
}

func (v blockingValue) MarshalJSON() ([]byte, error) {
	v.active.Add(1)
	defer v.active.Add(-1)
	v.started <- struct{}{}
	<-v.release
	return []byte("1"), nil
}

func TestBatchCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, 64)
	release := make(chan struct{})
	var active atomic.Int32
	values := make([]blockingValue, 64)
	for i := range values {
		values[i] = blockingValue{started, release, &active}
	}
	done := make(chan error, 1)
	go func() { _, err := omnison.MarshalBatch(ctx, values, 3); done <- err }()
	for range 3 {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatal("workers did not start")
		}
	}
	cancel()
	close(release)
	if err := <-done; !errors.Is(err, context.Canceled) || active.Load() != 0 || len(started) != 0 {
		t.Fatalf("err %v, active %d, extra work %d", err, active.Load(), len(started))
	}
	if _, err := omnison.UnmarshalBatch[int](ctx, nil, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestConcurrentLines(t *testing.T) {
	const n = 512
	var buf bytes.Buffer
	enc := omnison.NewLineEncoder(&buf)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := enc.Encode(message{"user", strconv.Itoa(i) + "\nx"}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	dec := omnison.NewLineDecoder(&buf, 0)
	values := make([]message, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := dec.Decode(&values[i]); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, v := range values {
		seen[v.Content] = true
	}
	for i := range n {
		if !seen[strconv.Itoa(i)+"\nx"] {
			t.Fatalf("missing %d", i)
		}
	}
	if err := dec.Decode(new(message)); err != io.EOF {
		t.Fatal(err)
	}
}

type shortWriter int

func (w *shortWriter) Write(b []byte) (int, error) { *w++; return len(b) - 1, nil }

func TestLineBoundaries(t *testing.T) {
	d := omnison.NewLineDecoder(strings.NewReader("1\r\n\n!\n2"), 1)
	var n int
	if err := d.Decode(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	for range 2 {
		if err := d.Decode(&n); err == nil {
			t.Fatal("invalid line")
		}
	}
	if err := d.Decode(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	for _, s := range []string{"12\n", "123456", "12"} {
		d := omnison.NewLineDecoder(strings.NewReader(s), 1)
		for range 2 {
			if !errors.Is(d.Decode(&n), omnison.ErrLineTooLong) {
				t.Fatal("limit", s)
			}
		}
	}
	var w shortWriter
	e := omnison.NewLineEncoder(&w)
	if err := e.Encode(make(chan int)); err == nil {
		t.Fatal("unsupported type")
	}
	for range 2 {
		if !errors.Is(e.Encode(1), io.ErrShortWrite) {
			t.Fatal("short write")
		}
	}
	if w != 1 {
		t.Fatal("partial write was retried")
	}
}

func TestPipeRoundTrip(t *testing.T) {
	if os.Getenv("OMNISON_PIPE_TEST") == "child" {
		d := omnison.NewLineDecoder(os.Stdin, 128<<10)
		e := omnison.NewLineEncoder(os.Stdout)
		for {
			var v message
			if err := d.Decode(&v); err == io.EOF {
				os.Exit(0)
			} else if err != nil {
				t.Fatal(err)
			}
			v.Role = "echo"
			if err := e.Encode(v); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPipeRoundTrip$")
	cmd.Env = append(os.Environ(), "OMNISON_PIPE_TEST=child")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	e, d := omnison.NewLineEncoder(in), omnison.NewLineDecoder(out, 128<<10)
	for i := range 8 {
		body := fmt.Sprintf("%d\n%s", i, strings.Repeat("云", i*4000))
		if err := e.Encode(message{"user", body}); err != nil {
			t.Fatal(err)
		}
		var got message
		if err := d.Decode(&got); err != nil || got != (message{"echo", body}) {
			t.Fatal(i, err)
		}
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.Decode(new(message)); err != io.EOF {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

type panicValue struct{}

func (panicValue) MarshalJSON() ([]byte, error) { panic("hook failed") }

func TestBatchPanic(t *testing.T) {
	defer func() {
		if v := recover(); v != "hook failed" {
			t.Errorf("panic was %v", v)
		}
	}()
	_, _ = omnison.MarshalBatch(context.Background(), make([]panicValue, 100), 8)
}

// More types than cache slots guarantee collisions, even on a cold start.
func TestConcurrentTypes(t *testing.T) {
	var types [300]reflect.Type
	for i := range types {
		types[i] = reflect.StructOf([]reflect.StructField{{
			Name: "Value", Type: reflect.TypeFor[int](), Tag: reflect.StructTag(fmt.Sprintf(`json:"v%d"`, i)),
		}})
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for worker := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i, typ := range types {
				v := reflect.New(typ)
				wire := []byte(fmt.Sprintf(`{"v%d":%d}`, i, worker))
				if err := omnison.UnmarshalStrict(wire, v.Interface()); err != nil {
					t.Error(err)
					return
				}
				out, err := omnison.Marshal(v.Elem().Interface())
				if err != nil || !bytes.Equal(out, wire) {
					t.Errorf("%s vs %s, %v", wire, out, err)
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
}
