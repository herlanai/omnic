# Omnison 并发严格解码与大对象序列化

> 项目更名后，历史结果中的包路径与测试名称已统一为 Omnison，测量数据保持原样。

> 下文记录第一轮优化。当前版本的并发严格解码及内存占用见[Sonic 专项对比](SONIC.md)。

2026 年 12 月 12 日 · Omnison `3df1cf2` → `c784d76` · Sonic v1.16.0 · Segment v0.5.4

**在 96 个工作协程下，重复消息的严格解码提升最大。** 用 `[]byte` 解码 Chat 时，Omnison 吞吐量达到旧版的 3.27 倍、Sonic 的 2.19 倍。把消息改成逐条不同的 Varied 后，提升缩小到旧版的 1.07 倍，吞吐量为 Sonic 的 67%。如果请求的原始类型是字符串，Omnison 在 LargeVaried 上达到 Sonic 的 2.33 倍。

**大对象和含 map 的结构体编码均有提升。** 三组样本的单协程吞吐量达到 Segment 的 1.10–1.21 倍，并发吞吐量达到 1.05–1.51 倍。单协程每次编码的内存分配次数，Mixed 从 7 次降至 1 次，Large 和 LargeVaried 从 13 次降至 1 次。

本轮没有测到 100 倍提升。数据来自单机、单进程的合成样本。线上选择应考虑正文重复程度、输入所有权和实际字段类型。此前四个框架的结果见[历史基线](COMPARISON.md)。

## 如何读表

耗时列是五轮的中位数，单位为 ns/op，越低越好。并发测试按总耗时除以全部协程完成的操作数计算，不能据此推算单次请求的延迟。吞吐倍率用对照耗时除以新版 Omnison 耗时，大于 1 表示新版更快。分配字节列单位为 B/op。接近 1 的差异可能受测量波动影响，各组最小值和最大值见[汇总 CSV](results/optimization.csv)。

## 并发严格解码

### 可复用的字节切片

对于 HTTP 请求体、池化缓冲区，使用 `UnmarshalStrict(data, &dst)`。调用结束即可复用输入切片。Sonic 启用 `CopyString`、`ValidateString` 和 `DisallowUnknownFields`，入口另做 UTF-8 检查。Omnison 在解析时校验 UTF-8。这里测量的是合法输入，严格校验边界见[契约测试](contract_test.go)。

| 样本 | 旧 Omnison | 新 Omnison | Sonic | 新 / 旧吞吐倍率 | 新 Omnison / Sonic 吞吐倍率 | 分配字节（旧 → 新） |
|---|---:|---:|---:|---:|---:|---:|
| Small | 12.58 | 12.95 | 38.97 | 0.97× | 3.01× | 18 → 18 |
| Chat | 1681 | 514.8 | 1128 | 3.27× | 2.19× | 5,328 → 1,348 |
| Varied | 1999 | 1864 | 1243 | 1.07× | 0.67× | 6,608 → 5,460 |
| Multilingual | 789.3 | 194.5 | 375.7 | 4.06× | 1.93× | 2,128 → 448 |
| Mixed | 514.2 | 181.6 | 106.9 | 2.83× | 0.59× | 1,154 → 512 |
| Large | 12453 | 1181 | 9292 | 10.54× | 7.87× | 75,105 → 3,556 |
| LargeVaried | 13505 | 12986 | 9918 | 1.04× | 0.76× | 86,241 → 87,909 |

Small 相比旧版慢约 3%。LargeVaried 的分配空间略有增加，且 Varied、Mixed 和 LargeVaried 上的 Sonic 吞吐量仍更高。正文各不相同的业务应优先参考这两组 Varied 样本。

### 已有不可变字符串

`UnmarshalStrictString(text, &dst)` 和 Sonic 的 `UnmarshalFromString` 都可以让字段引用原文。测试不计入从字节切片转换为字符串的成本。若少量字段需要长期保留，引用原文可能让整份输入无法回收。

| 样本 | Omnison | Sonic | Omnison / Sonic 吞吐倍率 |
|---|---:|---:|---:|
| Small | 10.59 | 39.62 | 3.74× |
| Chat | 527.1 | 539.7 | 1.02× |
| Varied | 572.3 | 594.9 | 1.04× |
| Multilingual | 484.1 | 301.2 | 0.62× |
| Mixed | 139.1 | 130.2 | 0.94× |
| Large | 1747 | 4007 | 2.29× |
| LargeVaried | 1934 | 4501 | 2.33× |

## 序列化

两端都调用返回独立字节切片的 `Marshal`，保留 HTML 转义和 map 键排序。计时前逐字节比对 `encoding/json` 的输出。Mixed 中只有三个键，这组结果不能外推到任意大小和类型的 map。

### 单协程

| 样本 | 旧 Omnison | 新 Omnison | Segment | 新 / 旧吞吐倍率 | 新 Omnison / Segment 吞吐倍率 | 分配字节（旧 → 新） |
|---|---:|---:|---:|---:|---:|---:|
| Mixed | 622.7 | 220.2 | 265.6 | 2.83× | 1.21× | 256 → 128 |
| Large | 45799 | 20516 | 22583 | 2.23× | 1.10× | 350,999 → 73,773 |
| LargeVaried | 55875 | 22785 | 25232 | 2.45× | 1.11× | 448,084 → 81,988 |

### 96 个工作协程

| 样本 | 旧 Omnison | 新 Omnison | Segment | 新 / 旧吞吐倍率 | 新 Omnison / Segment 吞吐倍率 | 分配字节（旧 → 新） |
|---|---:|---:|---:|---:|---:|---:|
| Mixed | 187.3 | 69.18 | 104.6 | 2.71× | 1.51× | 256 → 128 |
| Large | 34891 | 5468 | 5941 | 6.38× | 1.09× | 350,830 → 73,902 |
| LargeVaried | 38378 | 5733 | 5998 | 6.69× | 1.05× | 447,860 → 82,342 |

## 实现与限制

- **严格解码**。参考 Sonic v1.16.0 的按类型编译和字符串输入接口。Omnison 根据类型信息识别结构体数组，用四个请求内槽位保存最近已验证的字符串。比较包含首尾引号的完整原始字节。内容不同时重新解析，连续四次未命中后改用分块存储。块大小最多 16 KiB，超过 8 KiB 的单个字符串单独复制。请求之间没有共享的字符串字典。
- **map 与浮点数**。参考 Segment v0.5.4 的字符串 map 专门处理方式。内置字符串键和受支持的值类型可以直接编解码，`map[string]string` 一次遍历收集键值对，最多八对时使用栈上空间。编码按原始键排序，保留 HTML 转义、浮点数指数格式和非有限数报错。含 `map[string]any` 等不支持类型的值仍回退到标准库。
- **大响应**。数组首项编码后若达到 512 字节，就根据其宽度估算剩余容量。预留受限于每项 16 KiB 和总计约 1 MiB。首项异常大时可能多分配。临时池单个缓冲区的容量上限从 64 KiB 提至 256 KiB，以增加连续大响应之间的复用。超过 256 KiB 的结果直接把新数组交还调用方。这个上限约束单个缓冲区，进程常驻内存仍需在线上观察。

## 复测方法

使用 Apple M2 Max、darwin/arm64、Go 1.27.5。旧版取自 `3df1cf2`，两版使用相同的样本定义。Sonic v1.16.0 与 Segment v0.5.4 的选项见[基准代码](json_test.go)。两版交替执行五轮，每个测试目标时长 200 ms。单协程与并发测试均预热并检查结果，解码每轮使用新目标。并发基准使用 `GOMAXPROCS=12` 和 `RunParallel`，共 96 个工作协程。

Chat 的 32 条正文完全相同，Multilingual 的 8 条正文也相同。Large 把 Chat 每条正文重复 24 遍。Varied 的 32 条消息角色交替、轮次编号和正文长度不同。LargeVaried 把 Varied 每条正文重复 20 遍。这两组仍是合成样本，字段顺序固定。Mixed 是带 `map[string]string`、浮点数和整数的结构体。

在 `benchmarks` 目录下复测当前实现。若要复测旧版，请在其独立副本中使用本版的 `benchmarks/json_test.go`、旧版的 `parallel_test.go`，并跳过旧版未提供的 Immutable 基准。

```sh
go test -run '^$' -bench 'Benchmark(Parallel|Immutable)/.*/Strict/(Omnison|Sonic)$' -cpu=12 -benchtime=200ms -count=5
go test -run '^$' -bench 'Benchmark(JSON|Parallel)/(Large|LargeVaried|Mixed)/Encode/(Omnison|Segment)$' -cpu=12 -benchtime=200ms -count=5
```

[汇总 CSV](results/optimization.csv) · [优化前原始数据](results/optimization-before.txt) · [优化后及对照库原始数据](results/optimization-after.txt)
