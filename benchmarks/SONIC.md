# Omnison 与 Sonic 的并发严格解码对比

> 项目更名后，历史结果中的包路径与测试名称已统一为 Omnison，测量数据保持原样。

2026 年 12 月 12 日 · Apple M2 Max · 96 个工作协程 · Sonic v1.16.0

**在本机七组字节输入中，Omnison 的吞吐量中位数都高于两种 Sonic 配置。未达到 100 倍。** 对上轮落后的三组样本，Omnison 相对于上轮 Sonic 配置的吞吐量分别为 Varied 的 1.58 倍、LargeVaried 的 2.46 倍、Mixed 的 1.07 倍。与允许共享整份文档的 Sonic 相比，这三组分别为 1.11 倍、1.52 倍、1.04 倍。

Large 的正文完全重复，最有利于请求内复用。对各条消息正文不同的聊天请求，建议看 Varied 和 LargeVaried。Mixed 只包含三个 map 键，优势较小，五轮的取值范围与 SonicShared 存在重叠。Small 的字节和字符串输入相比旧版分别慢约 4% 和 2%。

耗时列为五轮 ns/op 中位数，越低越好。它等于并发运行时间除以完成的操作总数，不能代表单个请求的延迟。吞吐倍率用对照库耗时除以新版 Omnison 耗时，超过 1 表示新版更快。各次测量的范围与分配量见[汇总 CSV](results/sonic.csv)。

## 场景一 · 请求体是可复用的字节切片

Omnison 调用 `UnmarshalStrict`。Sonic 使用上轮的 `CopyString: true`，SonicShared 关闭逐字段复制。Sonic v1.16.0 的 [Unmarshal](https://github.com/bytedance/sonic/blob/v1.16.0/sonic.go) 会先把输入转换为字符串。两组 Sonic 均开启 `ValidateString`、`DisallowUnknownFields` 并额外检查 UTF-8，Omnison 在解析时执行检查。

| 样本 | 旧 Omnison | 新 Omnison | Sonic | SonicShared | 相对旧版 | 相对 Sonic | 相对 SonicShared | 新版分配次数 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Small | 13.24 | 13.75 | 40.81 | 41.39 | 0.96× | 2.97× | 3.01× | 2 |
| Chat | 554.6 | 299.1 | 1122 | 856.6 | 1.85× | 3.75× | 2.86× | 4 |
| Varied | 1968 | 827.9 | 1307 | 918.4 | 2.38× | 1.58× | 1.11× | 4 |
| Multilingual | 210.2 | 155.7 | 390.6 | 391.3 | 1.35× | 2.51× | 2.51× | 6 |
| Mixed | 181.8 | 103.6 | 110.7 | 107.6 | 1.75× | 1.07× | 1.04× | 4 |
| Large | 1226 | 611.1 | 9074 | 5786 | 2.01× | 14.85× | 9.47× | 5 |
| LargeVaried | 13735 | 4060 | 9979 | 6182 | 3.38× | 2.46× | 1.52× | 5 |

LargeVaried 的每次分配从 87,909 字节、12 次降至 84,286 字节、5 次。Mixed 的分配次数仍为 4 次，平均字节数由 512 增至 529。此处的数字包含新建解码目标的成本。

## 场景二 · 允许结果引用整份文档副本

两端从字节切片开始并计入转换时间。OmnisonShared 使用 `omnison.UnmarshalStrictString(string(data), &dst)`，SonicShared 使用上表相同的配置。这两种方式都可能因为一个短字段而保留整份副本。

| 样本 | OmnisonShared | SonicShared | 吞吐倍率 |
|---|---:|---:|---:|
| Small | 17.95 | 41.39 | 2.31× |
| Chat | 769 | 856.6 | 1.11× |
| Varied | 785.3 | 918.4 | 1.17× |
| Multilingual | 314.8 | 391.3 | 1.24× |
| Mixed | 96.02 | 107.6 | 1.12× |
| Large | 4071 | 5786 | 1.42× |
| LargeVaried | 4237 | 6182 | 1.46× |

## 场景三 · 上游已经提供不可变字符串

直接比较 `UnmarshalStrictString` 与 `UnmarshalFromString`。两端都可以引用字符串原文，计时不含任何输入转换。不要将这组数据直接用于估算 HTTP 字节请求体的成本。

| 样本 | 旧 Omnison | 新 Omnison | Sonic | 相对旧版 | 相对 Sonic | 新版分配次数 |
|---|---:|---:|---:|---:|---:|---:|
| Small | 11.23 | 11.42 | 40.42 | 0.98× | 3.54× | 1 |
| Chat | 561.5 | 270.8 | 553 | 2.07× | 2.04× | 2 |
| Varied | 579.6 | 336.3 | 614.4 | 1.72× | 1.83× | 2 |
| Multilingual | 499.7 | 147.1 | 329 | 3.40× | 2.24× | 4 |
| Mixed | 143.7 | 78.17 | 133.6 | 1.84× | 1.71× | 3 |
| Large | 1811 | 430 | 4063 | 4.21× | 9.45× | 2 |
| LargeVaried | 1922 | 619.2 | 4723 | 3.10× | 7.63× | 2 |

## 实现与代价

参考 [Sonic v1.16.0 的解析器](https://github.com/bytedance/sonic/blob/v1.16.0/internal/decoder/optdec/native.go)和[字符串 map 解码](https://github.com/bytedance/sonic/blob/v1.16.0/internal/decoder/optdec/node.go)，Omnison 在[类型分析](../plan.go)时标记符合条件的结构体。对紧凑的 `map[string]string` 和按字段顺序排列的纯字符串结构体数组，[位置索引](../spans.go)先验证键、分隔符和字符串，统计元素个数，再填充目标。布局不匹配、存在转义或者索引空间不足时，通用解码器从集合开头接管。额外扫描可能增加这类输入的耗时。

- 每份索引最多记录 16,384 对偏移量，在 64 位平台占 256 KiB。它只保存数字，由 `sync.Pool` 按需提供。冷启动时即使是小 map 也可能需要分配一份索引。若 96 个协程各持有一份，索引本身就占 24 MiB。池内对象数和进程内存没有固定上限，B/op 仅反映每次操作的平均分配量。
- 普通字节接口将长度不足 1 KiB 的字段和长正文分开存放，短字段块最大 16 KiB，正文块最大 128 KiB。更长的单个字段单独复制。保留字段可能延长整块内存的生命周期。字段复用只在同一请求内发生，必须匹配包括首尾引号的完整字节串。
- [ARM64 扫描器](../scan_arm64.s)以 64 字节为单位跳过普通 ASCII 字符。引号、反斜杠、控制字符和非 ASCII 字节均由通用逻辑继续处理。其他架构、竞态检测和 `-tags purego` 会走可移植实现，本报告没有测量这些构建的吞吐量。

## 复测方法

Apple M2 Max，darwin/arm64，Go 1.27.5。使用默认 GC 设置，单进程 `GOMAXPROCS=12`，`RunParallel` 配置 96 个工作协程。旧版为 `c784d76`。每个实现独立启动测试进程，交替执行五轮，每组目标时长 200 ms。每次解码使用新目标，计时前校验输出。字节接口增加清空输入副本后的所有权检查。测试代码见[并发基准](parallel_test.go)和[样本定义](json_test.go)。

Small 只有一个 ID。Chat 包含 32 条相同消息，Large 将每条正文重复 24 次。Varied 交替使用不同角色，逐条改变编号和正文长度。LargeVaried 将每条不同的正文重复 20 次。Multilingual 重复 8 条有中文、表情与转义的消息。Mixed 包含三个字符串键值对、浮点数与整数。单个基准内不同调用共用只读样本，字段顺序固定。结果未覆盖真实服务的调度、网络和多进程开销。

在 `benchmarks` 目录运行以下命令。复测旧版时使用对应提交的代码，只运行 Omnison 组。

```sh
for round in 1 2 3 4 5; do
  for codec in Omnison Sonic OmnisonShared SonicShared; do
    go test -run '^$' -cpu=12 -benchtime=200ms -count=1 \
      -bench "Benchmark(Parallel|Immutable)/.*/Strict/${codec}$"
  done
done
```

[汇总数据](results/sonic.csv) · [旧版原始结果](results/sonic-before.txt) · [新版和 Sonic 原始结果](results/sonic-after.txt) · [上一轮编解码报告](OPTIMIZATIONS.md)
