package omnison

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
)

// BatchError identifies the first failing input in a batch. Index is zero-based.
type BatchError struct {
	Index int
	Err   error
}

func (e *BatchError) Error() string { return fmt.Sprintf("omnison: item %d: %v", e.Index, e.Err) }
func (e *BatchError) Unwrap() error { return e.Err }

// MarshalBatch encodes independent documents in input order. A non-positive
// worker count selects GOMAXPROCS. The bound applies to this call only.
// No partial results are returned on cancellation or error.
func MarshalBatch[T any](ctx context.Context, values []T, workers int) ([][]byte, error) {
	return batch(ctx, len(values), workers, func(i int, dst *[]byte) error {
		b, err := Marshal(values[i])
		*dst = b
		return err
	})
}

// UnmarshalBatch decodes independent documents in input order using Unmarshal.
// Worker limits and failure handling are the same as MarshalBatch.
func UnmarshalBatch[T any](ctx context.Context, data [][]byte, workers int) ([]T, error) {
	return batch(ctx, len(data), workers, func(i int, dst *T) error {
		return Unmarshal(data[i], dst)
	})
}

// UnmarshalBatchStrict applies UnmarshalStrict to each document in input order.
// Worker limits and failure handling are the same as MarshalBatch.
func UnmarshalBatchStrict[T any](ctx context.Context, data [][]byte, workers int) ([]T, error) {
	return batch(ctx, len(data), workers, func(i int, dst *T) error {
		return UnmarshalStrict(data[i], dst)
	})
}

func batch[T any](ctx context.Context, n, workers int, process func(int, *T) error) ([]T, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]T, n)
	if n == 0 {
		return out, nil
	}
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	workers = min(workers, n)
	// Claim contiguous chunks to amortize scheduling and keep neighboring
	// writes on the same worker. No per-document goroutines or channels.
	chunk := min(64, max(1, n/workers/4))
	var next atomic.Int64
	var failure atomic.Pointer[BatchError]
	var panicked atomic.Pointer[any]
	done := ctx.Done()
	run := func() {
		// A user-provided JSON method can panic. Join all workers before
		// propagating the panic on the caller's goroutine.
		defer func() {
			if v := recover(); v != nil {
				panicked.CompareAndSwap(nil, &v)
			}
		}()
		for {
			start := int(next.Add(int64(chunk))) - chunk
			if start >= n {
				return
			}
			for i := start; i < min(start+chunk, n); i++ {
				select {
				case <-done:
					return
				default:
				}
				if panicked.Load() != nil {
					return
				}
				if e := failure.Load(); e != nil && i >= e.Index {
					return
				}
				if err := process(i, &out[i]); err != nil {
					e := &BatchError{i, err}
					for {
						prev := failure.Load()
						if prev != nil && prev.Index < i || failure.CompareAndSwap(prev, e) {
							return
						}
					}
				}
			}
		}
	}
	var wg sync.WaitGroup
	for i := 1; i < workers; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); run() }()
	}
	run()
	wg.Wait()
	if v := panicked.Load(); v != nil {
		panic(*v)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if e := failure.Load(); e != nil {
		return nil, e
	}
	return out, nil
}
