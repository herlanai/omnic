# Omnison

[English](README.md) · **简体中文**

[高并发解码对比 Sonic](benchmarks/SONIC.md) · [编解码优化记录](benchmarks/OPTIMIZATIONS.md) · [查看 Sonic、Omnison、Segment 和 json-iterator 四框架对比报告](benchmarks/COMPARISON.md) · [下载五轮实测汇总 CSV](benchmarks/results/medians.csv)

面向 OmniFlux 的 Go JSON 编解码包。主模块要求 Go 1.24 或更新版本，只依赖标准库。

## 快速开始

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
    // 如果端点只接受对象，可在这里拒绝值为 nil 的 in。
    return omnison.Append(dst, in)
}
```

## 接口和内存所有权

- `Marshal(v)` 返回独立的字节切片，适用于 Reply 和 SSE。输出默认转义 HTML 字符，按键排序编码 map。
- `Append(dst, v)` 从 `len(dst)` 开始追加，不写换行。容量足够时，常用结构体可复用原缓冲区。出错时返回原始 dst。
- `Unmarshal(data, &v)` 读取一个完整 JSON 值，忽略未知结构体字段。
- `UnmarshalStrict(data, &v)` 还会拒绝未知结构体字段和无效 UTF-8。
- `UnmarshalStrictString(text, &v)` 接受不可变的 Go 字符串。自研解码器只读访问输入，未转义的字段可以引用原文。短字段可能让整份输入长期保留。使用池化请求体时请继续调用字节切片接口。

三种解码都拒绝尾随的非空白内容，都允许重复键，按出现顺序处理。出错时目标可能已被部分写入，请丢弃该结果。

请求体大小限制由 HTTP 层负责。字节切片接口不会保留调用方的输入缓冲区。输入不超过 16 KiB 时，集合中的字符串可以共享一份私有拷贝。对紧凑的纯字符串记录，长度不足 1 KiB 的字符串可共享最大 16 KiB 的存储块，更长的字符串可共享最大 128 KiB 的存储块。长期保留单个字段可能使所在的整块内存无法回收。解析结构体数组时，只有带引号的完整字符串逐字节匹配，才会复用本次请求内已解码的值。自定义解码方法需要自行遵守 Go 的输入所有权约定。

## 并发和多进程

### 在 OmniFlux 中并发调用

每个请求直接调用 `UnmarshalStrict` 和 `Append` 即可。Go 调度器会把可运行的 goroutine 分配到多个系统线程上。Omnison 不修改进程的 `GOMAXPROCS`，也不会为单个请求创建后台工作协程。

- 同一份只读输入可以共享。每个并发调用需要独立的解码目标和可写缓冲区。响应写入完成后再把缓冲区放回池里。
- 首次并发使用同一类型只构建一次类型信息。缓存槽被其他类型占用时，按完整类型从并发映射读取，避免来回改写同一缓存槽。类型信息在进程生命周期内保留，请避免根据不可信输入动态生成大量类型。
- 自定义 JSON 方法访问的外部状态由调用方同步。

### 批量处理独立文档

```go
func roundTrip(ctx context.Context, inputs [][]byte) ([][]byte, error) {
    values, err := omnison.UnmarshalBatchStrict[Input](ctx, inputs, 4)
    if err != nil {
        return nil, err
    }
    return omnison.MarshalBatch(ctx, values, 4)
}
```

`MarshalBatch`、`UnmarshalBatch`、`UnmarshalBatchStrict` 并行处理多份独立的 JSON 文档，结果顺序与输入一致。最后一个参数限制单次调用的并发数，包含调用方自身。小于等于零时取当前 `GOMAXPROCS`。并发请求很多时，建议从每批 1 个工作协程开始，根据实测调节，避免每个请求同时用满 CPU。

任一文档失败时整批返回 nil 和 `*omnison.BatchError`。`Index` 是最靠前的失败项下标，从零开始，`errors.As` 可以取出原始错误。取消在文档之间生效。函数会等待已启动的工作结束，即使自定义方法触发 panic，也会先等待再在调用方重新抛出。批处理保留整批结果，大量数据可以分批送入。

### 通过管道在进程间传输

每个进程独立持有类型信息和内存池。下面的工作进程通过标准输入输出收发 NDJSON，每行一份完整的 JSON 文档。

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

同一进程内，多个 goroutine 可以共享同一个编码器或解码器。编码在锁外执行，写入按获取锁的顺序串行完成。写入失败后编码器停止写入。解码器逐行严格解码，单行上限默认 1 MiB，不含 LF 或 CRLF。格式错误后可继续读下一行，超限返回 `ErrLineTooLong` 并停止，读到末尾返回 `io.EOF`。

每条管道使用一个写端编码器。不同进程应各自使用独立管道，由父进程分发和汇总。进程内的锁无法保护多个进程同时写入同一文件或管道。框架不自动启动进程，也不负责进程管理。实际父子进程双向通信见 [TestPipeRoundTrip](concurrency_test.go)。

## 实现范围

参考 [Segment v0.5.4 的 JSON 实现](https://github.com/segmentio/encoding/tree/v0.5.4/json)，独立实现类型缓存、结构体编解码和字符串扫描。

- [plan.go](plan.go) 在第一次遇到类型时分析字段和标签。不可变的类型信息可并发读取。缓存槽发生冲突时按完整类型查找。
- [encode.go](encode.go) 为固定字段结构体预先拼接字段前缀。对于元素较大的数组，按首个元素估算剩余空间，单次预留上限约 1 MiB。临时缓冲区池只保留容量不超过 256 KiB 的数组，超过该长度的结果直接交给调用方。
- [map.go](map.go) 按字符串键排序。`map[string]string` 一次遍历收集键值对，最多 8 对时使用栈上空间。
- [decode.go](decode.go) 按声明顺序尝试直接匹配键和冒号，当输入不超过 128 字节且直接解码到不含 map 或切片的结构体时，还会一起匹配分隔符和字符串起始引号。遇到乱序、转义键或大小写变体，通用解析器从当前字段继续。
- [spans.go](spans.go) 对紧凑的字符串 map、纯字符串结构体数组先记录位置，再按数量分配。池中每个索引最多存放 16,384 对偏移量，在 64 位平台占用 256 KiB。遇到转义、布局不匹配或集合超限时由通用解码器处理。详见[并发解码对比](benchmarks/SONIC.md)。
- ARM64 的 [scan_arm64.s](scan_arm64.s) 每次跳过 64 字节的普通 ASCII 文本。其他架构、竞态检测和 `-tags purego` 使用可移植实现。
- [string.go](string.go) 每次扫描 8 字节，遇到特殊字符时单独处理。[unescape.go](unescape.go) 处理 JSON 转义和 UTF-16 代理对。

自研路径覆盖字符串、布尔、整数、浮点数、指针、非字节切片、键为内置 `string` 且值类型受支持的 map 和由它们组成的普通结构体，支持 `omitempty` 与 `omitzero`。遇到其他 map、数组、接口、递归类型、匿名嵌入、`[]byte`、`json.Number`、`json.RawMessage`、`,string` 或自定义编解码方法时，整棵值交给 `encoding/json`。这些场景不适用下方的性能结论。错误类型和文本可能与标准库不同。

## 复测

[自适应解码实测数据](benchmarks/results/adaptive.csv)对比本版与 v0.1.2，测试环境为 Apple M2 Max、Go 1.27.5、darwin/arm64、`GOMAXPROCS=12`。各行包含单轮目标时长、中位数和每轮耗时。耗时变化为负表示更快。Parallel 和 Immutable 使用 96 个工作协程，衡量整体吞吐量。

下表和[四框架对比报告](benchmarks/COMPARISON.md)保留优化前的历史数据。上一轮并发解码数据见[Sonic 对比](benchmarks/SONIC.md)，map 和大响应编码见[编解码优化记录](benchmarks/OPTIMIZATIONS.md)。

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

[独立基准模块](benchmarks/json_test.go) 使用 OmniFlux 的 Small（11 字节）和 Chat（32 条消息，3988 字节）样本，另加含中文、引号、换行、HTML 和 emoji 的 Multilingual（8 条消息）。计时前校验编码结果和解码字段。各轮解码均新建目标，Append 则复用足够大的输出缓冲区。

Strict 对照 OmniFlux 的请求处理方式。Segment 使用 UTF-8 校验、`DisallowUnknownFields`、剩余输入检查和小请求的 `bytes.Clone` 加 `DontCopyString`。本表的 Decode 比较 Omnison 和 Segment 的默认 `Unmarshal`。所有数据为预热后单协程编解码耗时，不包括 HTTP 读写。

### 实测中位数

Apple M2 Max，darwin/arm64，Go 1.27.5，每组 5 次，单位 ns/op，越低越好。倍率为 Segment 耗时除以 Omnison 耗时。表中空白项未测试。

| 样本 | 操作 | Omnison | Segment v0.5.4 | 倍率 | jsoniter v1.1.12 | Sonic v1.16.0 | 标准库 |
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

Small 的 Append 相差 0.07 ns，视为持平。Chat 严格解码每次分配 4 次、5328 字节，Segment 对应为 5 次、6576 字节。较少的分配次数不保证使用更少的内存，例如 Multilingual 默认解码每次分配 2128 字节，Segment 为 1176 字节。

这些结果只反映该机器上的三个样本，未达到 100 倍。字段顺序、转义密度、目标类型、Go 版本和 CPU 都可能改变结果。

### 并发吞吐量

在同一台 Apple M2 Max 上使用 Go 1.27.5 和 Segment v0.5.4。每组取 5 次吞吐量中位数，越高越好。倍率为 Omnison 吞吐量除以 Segment 吞吐量。每个进程启动其 `GOMAXPROCS` 8 倍的工作协程。表中的 1×12 和 4×3 都有 96 个工作协程，均由 Go 调度到系统线程，未固定线程或绑定 CPU。

[单进程基准](benchmarks/parallel_test.go) 使用 `RunParallel`。Append 为每个协程单独预分配输出，Encode 每次返回独立切片，Strict 每次使用新目标。[多进程基准](benchmarks/process_test.go) 启动 4 个独立进程，预热并检查结果后，用管道同时释放各子进程，按总完成量和实际经过时间计算。该测试不含进程启动、关闭或逐条 IPC 传输耗时。两个基准均直接调用单条接口，不包含批处理调度开销。

| 样本 | 操作 | 进程 × GOMAXPROCS | Omnison 百万份/秒 | Segment 百万份/秒 | 倍率 |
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

在 1×12 下，Chat 和 Multilingual 的独立切片编码差距约为 1% 或更小，视为持平。Chat 的 Append 和严格解码分别领先约 20% 和 26%。同一进程内将并行度从 4 提高至 12，Chat 的 Append 吞吐继续上升，独立切片编码和严格解码吞吐则下降。对 OmniFlux 的响应热路径，推荐每个请求独占缓冲区并使用 Append。选取进程数时还需实测内存占用与实际传输成本。

在 `benchmarks` 目录中运行以下命令复测。多进程测试只统计吞吐量，父进程的内存分配计数不代表子进程总量。

```sh
go test -run '^$' -bench BenchmarkParallel -cpu=1,4,12 -count=5 -benchtime=200ms
go test -run '^$' -bench BenchmarkProcesses -cpu=12 -count=5 -benchtime=500ms
```
