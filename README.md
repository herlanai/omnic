# Omnison

**English** · [简体中文](README.zh-CN.md)

Omnison is a Go JSON codec for OmniFlux. The core module requires Go 1.24 or later and uses only the standard library.

[Concurrent decoding vs Sonic (in Chinese)](benchmarks/SONIC.md) · [Encoding and decoding results (in Chinese)](benchmarks/OPTIMIZATIONS.md) · [Compare Sonic, Omnison, Segment, and json-iterator (in Chinese)](benchmarks/COMPARISON.md) · [Benchmark medians (CSV)](benchmarks/results/medians.csv)

## Quick start

```go
import "github.com/herlanai/omnison"

type Input struct {
    Model  string `json:"model"`
    Stream bool   `json:"stream,omitempty"`
}

func echo(body []byte, dst []byte) ([]byte, error) {
    var in *Input
    if err := omnison.UnmarshalStrict(body, &in); err != nil {
        return dst, err
    }
    // Reject a nil input here if the endpoint requires an object.
    return omnison.Append(dst, in)
}
```

## API and buffer ownership

- `Marshal(v)` returns an independent byte slice suitable for an OmniFlux Reply or a server-sent event. It escapes HTML characters and sorts map keys by default.
- `Append(dst, v)` appends one JSON value at `len(dst)` without a newline. For common structs, it reuses the backing array when capacity permits. On error it returns the original `dst`.
- `Unmarshal(data, &v)` reads one complete JSON value and ignores unknown struct fields.
- `UnmarshalStrict(data, &v)` also rejects unknown struct fields and invalid UTF-8.
- `UnmarshalStrictString(text, &v)` accepts an immutable Go string. The native decoder reads a read-only byte view and can return substrings. A short field can keep the entire input alive. Use the byte API for pooled request bodies.

All decoders reject trailing non-whitespace data and process duplicate keys in input order. Discard the destination on error because it may have been partially updated.

Set request body limits in the HTTP layer. The byte APIs do not retain the caller's input buffer. Collections in documents up to 16 KiB can share a private copy. In compact string records, plain strings shorter than 1 KiB share blocks of up to 16 KiB. Larger strings can share up to 128 KiB. A field kept after decoding can retain its block. For repeated fields in arrays of structs, the decoder can reuse a previously decoded string after matching the entire quoted token. This cache never crosses request boundaries. Custom decoding methods must copy any input bytes they retain.

## Concurrency and multiple processes

### Concurrent requests in OmniFlux

Call `UnmarshalStrict` and `Append` directly in each request handler. Go schedules runnable goroutines across OS threads. Omnison leaves `GOMAXPROCS` unchanged and creates no background workers for individual requests.

- Share read-only inputs freely. Give each concurrent call its own decode destination and writable buffer. Return a response buffer to the pool only after the write completes.
- Omnison builds metadata once per type, even when several callers encounter it at the same time. If two types share a cache slot, Omnison looks up the full type in a concurrent map. Metadata stays in memory for the lifetime of the process, so avoid generating unbounded numbers of types from untrusted input.
- Synchronize access to any shared state used by custom JSON methods.

### Batches of independent documents

```go
func roundTrip(ctx context.Context, inputs [][]byte) ([][]byte, error) {
    values, err := omnison.UnmarshalBatchStrict[Input](ctx, inputs, 4)
    if err != nil {
        return nil, err
    }
    return omnison.MarshalBatch(ctx, values, 4)
}
```

`MarshalBatch`, `UnmarshalBatch`, and `UnmarshalBatchStrict` process independent documents in parallel and preserve input order. The last argument limits workers per call, including the caller. Zero or a negative value selects the current `GOMAXPROCS`. When many requests already run concurrently, start with one worker per batch and measure before increasing the limit.

If any document fails, the batch returns `nil` and an `*omnison.BatchError`. Its `Index` identifies the earliest failing input, starting at zero. Use `errors.As` to inspect the underlying error. Workers check for cancellation between documents. The call waits for active workers to finish before returning or propagating a panic from a custom method to the caller. Split large workloads into smaller batches to limit memory use, since each batch retains all its results.

### Streaming between processes

Each process has its own type cache and buffer pool. The worker below reads and writes newline-delimited JSON (NDJSON), one document per line. Pass `os.Stdin` and `os.Stdout` to use standard streams.

```go
func worker(r io.Reader, w io.Writer) error {
    dec := omnison.NewLineDecoder(r, 1<<20)
    enc := omnison.NewLineEncoder(w)
    for {
        var in Input
        if err := dec.Decode(&in); err == io.EOF {
            return nil
        } else if err != nil {
            return err
        }
        if err := enc.Encode(in); err != nil {
            return err
        }
    }
}
```

Goroutines in one process can share a line encoder or decoder. The encoder prepares records concurrently and writes them in lock acquisition order. An I/O error stops further writes. The decoder reads one line at a time in strict mode. Its default limit is 1 MiB per line, excluding LF or CRLF. You can continue after a malformed line. An oversized line returns `omnison.ErrLineTooLong` and stops decoding. End of input returns `io.EOF`.

Use one encoder per pipe. Give each child process a separate pipe and let the parent distribute work and collect results. An in-process lock cannot coordinate writes from separate processes to the same file or pipe. The application manages the process lifecycle. See [TestPipeRoundTrip](concurrency_test.go) for a bidirectional parent-child example.

## Implementation and coverage

Omnison implements its own type cache, struct codec, and string scanner, drawing on [Segment v0.5.4's JSON implementation](https://github.com/segmentio/encoding/tree/v0.5.4/json).

- [plan.go](plan.go) inspects fields and tags on first use. The resulting immutable metadata supports concurrent reads. Cache collisions fall back to a full type lookup.
- [encode.go](encode.go) precomputes field prefixes for structs with a fixed set of keys. For large array elements it estimates the remaining output size, reserving at most 1 MiB extra per estimate. The scratch pool retains buffers up to 256 KiB. Larger results transfer their backing array to the caller.
- [map.go](map.go) sorts string keys. It collects keys and values together for `map[string]string`, using stack storage for up to eight pairs.
- [decode.go](decode.go) matches keys and colons directly when fields appear in declaration order. For documents up to 128 bytes decoded directly into structs without maps or slices, it also matches field separators and opening quotes in one step. On a mismatch, the general parser resumes at the current field. This covers reordered, escaped, and case-insensitive keys.
- [spans.go](spans.go) indexes compact string maps and arrays of all-string structs before allocating the destination. A pooled index holds at most 16,384 pairs of offsets (256 KiB on 64-bit platforms). Escapes, unsupported layouts and longer collections use the general decoder. See the [Sonic comparison](benchmarks/SONIC.md) for the throughput and memory tradeoffs.
- On ARM64, [scan_arm64.s](scan_arm64.s) skips clean 64-byte ASCII blocks. Other CPUs, race builds and `-tags purego` use the portable scanner.
- [string.go](string.go) scans eight bytes at a time and handles special characters separately. [unescape.go](unescape.go) handles JSON escapes and UTF-16 surrogate pairs.

The optimized path supports strings, booleans, integers, floats, pointers, non-byte slices, maps keyed by the built-in `string` type with supported values, and plain structs composed of those types. It honors `omitempty` and `omitzero`.

Omnison delegates the entire value to `encoding/json` for other map types, arrays, interfaces, recursive types, embedded fields, `[]byte`, `json.Number`, `json.RawMessage`, the `,string` tag option, or custom codec methods. The performance results below do not apply to those cases. Error types and messages may differ from the standard library.

## Tests and benchmarks

```sh
go test -race ./...
go vet ./...
go test -fuzz=FuzzJSON -fuzztime=30s
go test -fuzz=FuzzEnvelope -fuzztime=30s
go test -fuzz=FuzzStringRows -fuzztime=30s
go test -fuzz=FuzzAdaptiveObject -fuzztime=30s
cd benchmarks
go test -run '^$' -bench BenchmarkAdaptive -benchmem -benchtime=250ms -count=5
go test -run '^$' -bench BenchmarkJSON -benchmem -benchtime=250ms -count=5
```

The [adaptive decoding results](benchmarks/results/adaptive.csv) compare this implementation with v0.1.2 on Apple M2 Max, Go 1.27.5, darwin/arm64, with `GOMAXPROCS=12`. Each row includes the round duration, medians and individual timings. Negative changes indicate lower ns/op. Parallel and Immutable use 96 workers and measure aggregate throughput.

The tables below and the [five-sample comparison (in Chinese)](benchmarks/COMPARISON.md) record the earlier baseline. See the [concurrent decoding update (in Chinese)](benchmarks/SONIC.md) and the [earlier measurements (in Chinese)](benchmarks/OPTIMIZATIONS.md) for the new map and float paths, large responses, and concurrent decoding of both repeated and distinct messages.

The [separate benchmark module](benchmarks/json_test.go) uses OmniFlux's Small (11 bytes) and Chat (32 messages, 3,988 bytes) fixtures. Multilingual contains eight messages with Chinese text, quotes, line breaks, HTML, and emoji. Benchmarks verify encoded bytes and decoded fields before timing. Each decode uses a fresh destination. Append reuses a buffer with sufficient capacity.

Strict follows OmniFlux request handling. Segment validates UTF-8 through the benchmark wrapper, rejects unknown fields with `DisallowUnknownFields`, and checks for unconsumed input. For small requests, the wrapper combines `bytes.Clone` with `DontCopyString`. The Decode rows here compare the default `Unmarshal` functions of Omnison and Segment. These single-goroutine measurements exclude warmup and HTTP I/O.

### Median time per operation

Apple M2 Max, darwin/arm64, Go 1.27.5. Each time is the median of five runs in ns/op. Lower is better. Speedup is Segment time divided by Omnison time. Blank cells indicate combinations omitted from this run.

| Sample | Operation | Omnison | Segment v0.5.4 | Speedup | jsoniter v1.1.12 | Sonic v1.16.0 | Go stdlib |
|---|---|---:|---:|---:|---:|---:|---:|
| Small | Encode | 24.31 | 35.32 | 1.45× | 49.58 | 234.5 | 137.7 |
| Small | Strict | 43.76 | 62.2 | 1.42× | 86.71 | 220.9 | 406.5 |
| Small | Decode | 44.58 | 50.32 | 1.13× |  |  |  |
| Small | Append | 17.65 | 17.72 | 1.00× |  |  |  |
| Chat | Encode | 1889 | 2022 | 1.07× | 8425 | 6605 | 5008 |
| Chat | Strict | 2279 | 2814 | 1.23× | 6543 | 5908 | 13460 |
| Chat | Decode | 2195 | 3170 | 1.44× |  |  |  |
| Chat | Append | 1308 | 1593 | 1.22× |  |  |  |
| Multilingual | Encode | 1296 | 1376 | 1.06× | 1573 | 2035 | 1879 |
| Multilingual | Strict | 1879 | 4189 | 2.23× | 3540 | 2282 | 7568 |
| Multilingual | Decode | 1893 | 3714 | 1.96× |  |  |  |
| Multilingual | Append | 1142 | 1216 | 1.06× |  |  |  |

The 0.07 ns difference for Small Append is effectively a tie. Strict Chat decoding used 4 allocations and 5,328 bytes per operation with Omnison, compared with 5 allocations and 6,576 bytes with Segment. Fewer allocations can still mean more bytes. For example, default Multilingual decoding allocated 2,128 bytes with Omnison and 1,176 bytes with Segment.

These three samples on this machine did not show a 100× speedup. Field order, escape frequency, destination type, Go version, and CPU can all change the results.

### Concurrent throughput

The same Apple M2 Max ran Go 1.27.5 and Segment v0.5.4. Throughput is the median of five runs in millions of documents per second. Higher is better. Speedup is Omnison throughput divided by Segment throughput.

Each process runs eight workers per unit of `GOMAXPROCS`. Both 1×12 and 4×3 use 96 worker goroutines. Go schedules them across OS threads without thread pinning or CPU affinity.

The [single-process benchmark](benchmarks/parallel_test.go) uses `RunParallel`. Append preallocates a separate buffer per goroutine, Encode returns a fresh slice per call, and Strict decodes into a fresh destination. The [multiprocess benchmark](benchmarks/process_test.go) starts four processes, checks results, and warms up each process before releasing them together through a pipe. It divides the total number of completed operations by elapsed wall time. It excludes startup, shutdown, and per-document IPC. Both benchmarks call the single-document API directly and exclude batch scheduling overhead.

| Sample | Operation | Processes × GOMAXPROCS | Omnison (M docs/s) | Segment (M docs/s) | Speedup |
|---|---|---:|---:|---:|---:|
| Chat | Append | 1×1 | 0.759 | 0.633 | 1.20× |
| Chat | Append | 1×4 | 3.001 | 2.501 | 1.20× |
| Chat | Append | 1×12 | 6.329 | 5.283 | 1.20× |
| Chat | Encode | 1×1 | 0.484 | 0.426 | 1.13× |
| Chat | Encode | 1×4 | 0.920 | 0.857 | 1.07× |
| Chat | Encode | 1×12 | 0.841 | 0.831 | 1.01× |
| Chat | Encode | 4×3 | 2.079 | 1.938 | 1.07× |
| Chat | Strict | 1×1 | 0.374 | 0.291 | 1.28× |
| Chat | Strict | 1×4 | 0.674 | 0.544 | 1.24× |
| Chat | Strict | 1×12 | 0.573 | 0.454 | 1.26× |
| Chat | Strict | 4×3 | 1.710 | 1.346 | 1.27× |
| Multilingual | Append | 1×12 | 7.508 | 6.868 | 1.09× |
| Multilingual | Encode | 1×12 | 2.637 | 2.640 | 1.00× |
| Multilingual | Strict | 1×12 | 1.225 | 0.915 | 1.34× |
| Small | Append | 1×12 | 337.154 | 239.349 | 1.41× |
| Small | Encode | 1×12 | 122.534 | 84.818 | 1.44× |
| Small | Strict | 1×12 | 78.989 | 52.493 | 1.50× |

At 1×12, Encode throughput for Chat and Multilingual differed by about 1% or less between the two codecs. Omnison led by about 20% on Chat Append and 26% on Chat Strict. Raising single-process parallelism from 4 to 12 increased Chat Append throughput while Encode and Strict throughput dropped.

For frequently used OmniFlux response handlers, use `Append` with a separate buffer per request. Measure memory use and transport costs before choosing a process count.

Run these commands from `benchmarks`. The multiprocess benchmark reports throughput only. The parent's allocation counts do not include child heaps.

```sh
go test -run '^$' -bench BenchmarkParallel -cpu=1,4,12 -count=5 -benchtime=200ms
go test -run '^$' -bench BenchmarkProcesses -cpu=12 -count=5 -benchtime=500ms
```
