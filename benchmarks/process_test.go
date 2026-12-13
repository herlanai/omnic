package benchmarks

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"sync"
	"testing"
)

// BenchmarkProcesses measures aggregate codec throughput in four independent
// Go runtimes. Setup, startup, warmup and shutdown are outside the timer.
// No per-record transfer is involved. Allocation counters in the parent do
// not measure child heaps; use BenchmarkParallel for allocation comparisons.
func BenchmarkProcesses(b *testing.B) {
	for _, op := range []string{"Encode", "Strict"} {
		for _, name := range []string{"Omnison", "Segment", "Sonic", "Jsoniter"} {
			b.Run("Chat/"+op+"/"+name, func(b *testing.B) {
				b.StopTimer()
				const count = 4
				per := max(1, runtime.GOMAXPROCS(0)/count)
				exe, err := os.Executable()
				if err != nil {
					b.Fatal(err)
				}
				// Closing the only writer releases all readers at once.
				gate, release, err := os.Pipe()
				if err != nil {
					b.Fatal(err)
				}
				defer gate.Close()
				defer release.Close()
				var readers []*bufio.Reader
				var children []*exec.Cmd
				for i := range count {
					n := b.N / count
					if i < b.N%count {
						n++
					}
					cmd := exec.Command(exe, "-test.run=^TestCodecProcess$")
					cmd.Env = append(os.Environ(), fmt.Sprintf("OMNISON_BENCH_CHILD=%s %s %d %d", name, op, n, per))
					cmd.Stdin = gate
					cmd.Stderr = os.Stderr
					out, err := cmd.StdoutPipe()
					if err != nil {
						b.Fatal(err)
					}
					if err := cmd.Start(); err != nil {
						b.Fatal(err)
					}
					b.Cleanup(func() {
						if cmd.ProcessState == nil {
							_ = cmd.Process.Kill()
							_ = cmd.Wait()
						}
					})
					children = append(children, cmd)
					readers = append(readers, bufio.NewReader(out))
				}
				await := func(expected string) {
					for _, r := range readers {
						line, err := r.ReadString('\n')
						if err != nil || line != expected+"\n" {
							b.Fatalf("child: %q, %v", line, err)
						}
					}
				}
				await("ready")
				b.ResetTimer()
				b.StartTimer()
				if err := release.Close(); err != nil {
					b.Fatal(err)
				}
				await("done")
				b.StopTimer()
				for _, cmd := range children {
					if err := cmd.Wait(); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "docs/s")
			})
		}
	}
}

func TestCodecProcess(t *testing.T) {
	args := os.Getenv("OMNISON_BENCH_CHILD")
	if args == "" {
		t.Skip("subprocess helper")
	}
	var name, op string
	var n, procs int
	if _, err := fmt.Sscan(args, &name, &op, &n, &procs); err != nil {
		t.Fatal(err)
	}
	runtime.GOMAXPROCS(procs)
	input := any(conversation())
	wire, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range codecs {
		if c.name != name {
			continue
		}
		var dst chat
		if err := c.decode(wire, &dst); err != nil || !reflect.DeepEqual(dst, input) {
			t.Fatal(err)
		}
		if out, err := c.encode(input); err != nil || !bytes.Equal(out, wire) {
			t.Fatal(err)
		}
		fmt.Println("ready")
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		workers := procs * 8
		for i := range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := i; j < n; j += workers {
					var err error
					if op == "Encode" {
						_, err = c.encode(input)
					} else {
						err = c.decode(wire, new(chat))
					}
					if err != nil {
						t.Error(err)
						return
					}
				}
			}()
		}
		wg.Wait()
		fmt.Println("done")
		return
	}
	t.Fatal("unknown codec")
}
