# tablefile

读写表格文件：CSV（任何方言、任何字符集）、Parquet、Arrow IPC（文件与流）、Avro 对象容器文件。每种格式都读成同一种表：`columns`（列名）加 `rows`（每格是文字或 null），另附带类型的 `schema`；值写成精确的规范文字，不经二进制浮点（十进制按精度，时间戳带时区时是 UTC 瞬间、不带时是本地时间，嵌套类型是 JSON 文字），写入时读同样的文字。与 dataprep、reconcile 的表同形（它们的格子不为 null，对接时把 null 换成它们的空值写法）。

| 操作 | 做什么 |
| --- | --- |
| `detectCsv` | 认出字符集（BOM、合法的 UTF-8、UTF-16/32 的零字节，否则在各旧字符集里按文字的写法打分）与方言（分隔符、引号、转义符、表头，照 CleverCSV 的模式分乘类型分） |
| `readCsv` | 按给定或探测的字符集与方言流式读，坏记录带记录号、行号、字节偏移报出、照常读下去；可按列读成类型；只留请求的窗口，`next` 接着读下一页 |
| `writeCsv` | 按方言、引号策略、字符集写，可写 BOM、可防公式注入 |
| `readTable` | 按内容认出 Parquet、Arrow IPC 文件或流、Avro，映射模式，只解码请求的列与窗口 |
| `writeTable` | 按给定的模式写成这几种格式之一，可选压缩 |

## 不可信的输入与限额

- 不可信输入的语料在 `tests/data/hostile`（parquet-testing 的 bad_data、arrow-testing 的 clusterfuzz 用例、Avro 的必须拒绝的向量，来源与许可在 `sources.json`）：每个都读成一个结果，不出错、不崩溃。
- 文件从谁那里来都可能：读不了的文件是正常的结果（`valid: false` 与问题），坏在里面的地方报出位置、读下去；错误只有处理不了的请求（`gear.invalid_request`）与时间用完（`gear.timeout`，读循环每一千条查一次截止时间）。
- 限额在 `gear.yaml` 的 `config.limits`（契约的 `info.description` 列出默认值）：文件大小、一个字段、字段数、嵌套深度、一次回答的格子数、问题数、解压与解码的字节、探测读的样本。Parquet 在解码之前先读每页的页头，按声明的大小扣预算，解压按声明的大小封顶（解压炸弹不会被展开）；Arrow 经有预算的分配器；Avro 块的声明大小与解压后的大小一起封顶。
- **大文件怎样到达**：现在文件以 base64 放在请求里（不超过 `file_bytes`，最大 1 GiB），读按窗口分页、内存只随一页增长。核心从 `io.Reader` 按 64 KiB 块读（`ops.CountRecords` 与 `TestStreamingKeepsMemoryBounded`：读约 190 MB 的流，测试限它的堆增长在 16 MiB 以内），所以以后按引用传的文件（文件存储的短期链接，与 [dataprep #2](https://github.com/ZhijieGears/dataprep/issues/2) 是同一个未决问题）只要把读者换成按范围读的 `io.Reader`；CSV 的 `next` 已经给出下一页开始的字节偏移。

## 字符集

解码一律经 gearkit 的 `charset`（WHATWG Encoding Standard 的标签与解码算法，测试逐个指针核对全部索引），与 mail 读邮件是同一份（gearkit go/v0.10.0）。多字节字符集（Shift_JIS、Big5、GBK）里尾字节可能等于 `|` 或 `\`：扫描器按 `charset.CharLen` 跨过整个字符，不在字符中间切字段。

- 契约：[`contract/openapi.yaml`](contract/openapi.yaml)；清单：[`gear.yaml`](gear.yaml)。改了契约后跑 `go generate ./gen/...`，再 `go mod tidy`：骨架没有操作，`gen/` 不引用 `github.com/go-faster/errors` 与 `github.com/go-faster/jx`，它们在 `go.mod` 里是 `// indirect`；第一个操作生成后 `gen/` 直接引用它们，`go mod tidy` 把它们改成直接依赖，不提交这一步 gearcheck 的整洁检查就失败。
- 各语言的实现都要通过的用例：`tests/cases/<操作>.json`，一个操作一个文件（`operation`、`cases`）。每个用例是一批里的一项：`params` 是整批共用的参数，`gear_test.go` 的 `batch` 写明哪几个字段组成请求里的一项（`a_text:a` 把用例的 `a_text` 放进那一项的 `a`，用例里没有的字段不放进那一项；只写一个不带 `:` 的字段时，那一项就是这个字段的值本身），其余字段是这一项的结果；`batch` 的字段为空时，用例的 `request` 是整个请求，其余字段是整个响应。`note` 是用例的说明，不参与比较。用例里的数读成 `json.Number`，保留原文（`1.10` 不变成 `1.1`）原样发出；结果与用例按数值精确比、不按写法（`1.1` 等于 `1.10`，超出 float64 精度的整数也分得开）；结果只能近似时（浮点计算、迭代求解），期望的对象里写 `tolerance`（相对容差，一个数），这个对象自己那一层两边都是数的字段（JSON 数，或两边都是写成数的字符串）在 |实际−期望| ≤ 容差×|期望| 时算相等，嵌套的对象照样精确比，结果里出现 `tolerance` 算不等——读与比只在 `internal/casejson`，`gear_test.go` 与 `bench/` 都用它。同一组 `params` 的用例合成一批发出，超过契约里那个字段的 `maxItems` 时分成几批。
- Go：`github.com/ZhijieGears/tablefile`；`tablefile.New(数据目录, 配置)` 实现生成的 `gen.Handler`，`Open`、`Handler`、`Manifest` 与 `New` 的签名每个 Gear 都一样（没有数据的也收数据目录、不用它；gearcheck 核对），launchpad 在进程内直接调，远程调用用 `gen.Client`，签名相同。操作的错误响应引用契约里的 `#/components/responses/Problem`，`Gear.NewError` 用 `gearkit.ProblemFor` 填它。
- 单独运行：`gear-tablefile serve --socket PATH` 或 `--port N`，有数据时加 `--data DIR`，有模型时加 `--models DIR`，配置用 `--config FILE`；`/healthz`、`/manifest` 与 `Gear-Timeout` 头来自 [gearkit](https://github.com/ZhijieGears/gearkit)。
- 每个期望值写明出处（launchpad `gears/README.md` 2.4 节）：每个用例的 `source` 是外部出处的网址（`https://…`：法规或官方的例题、官方计算器的输出、标准的测试向量），或 `reference`（`tests/make/` 的参照实现算出、或 `tests/sources/` 下存的参照输出，两者至少有一个）；实现回显的字段（例如所用规则的版本）列在文件的 `echo` 里，不参与比较；结果里嵌套的字段写成路径（`symbols.position`，经过列表时对每一项）。`TestCaseSources` 查每个用例都写了。
- 要靠构建标签才编进来的部分（默认不该编进来的：要专利许可的编解码，例如 image 的 `heic`；要 C 库的）：标签写进 `gear.yaml` 的 `build_tags`。用例里写 `without: {<标签>: {<字段>: <没编进它时的期望值>, …}}`，值为 `null` 的字段那时不出现；带这个标签编译的测试文件里写 `func init() { casejson.Built["<标签>"] = true }`。`gear_test.go` 与 `bench/cases` 读用例时按这次编进了哪些换上对应的期望值。gearcheck 核对代码里用到的标签（`//go:build` 与 `casejson.Built` 的键）正是 `build_tags` 声明的，并对每个标签多跑一轮 lint 与测试（devkit 的 README），Gear 自己不写再跑一遍测试的代码；标签要 C 库时，`ci.yml` 给 `go-gear.yml` 加 `apt-packages: <Ubuntu 包名>`。
- `tests/make/`：程序生成的用例的生成器与参照实现，一个 Go 的 `main` 包：`go run ./tests/make <目录>` 把它生成的文件按在 `tests/` 下的相对路径（`cases/<操作>.json`、`sources/…`）写进那个目录；`TestGeneratedCasesAreCurrent` 重新生成、逐字节比提交的文件，CI 里随测试一起跑；它不能导入被测的实现（模块里只许 `internal/casejson`），否则写进去的是实现回显。改了生成器后跑 `go run ./tests/make tests` 再提交。没有 `tests/make/` 时这项不跑。
- 加载单位（数据包、原始文件、模型与从代码或数据建出来的东西）在 `New` 里登记进 `gearkit.Units`，默认启动时加载，配置的 `lazy` 改成第一次用到时（只由项目选）。测试在启动时加载的方式下跑全部用例；懒加载只验证两件事（launchpad `gears/README.md` 2.5 节）：`gear_test.go` 的 `unitCase` 给每个单位指定一条用到它的用例（文件与 `note`），`TestLazyUnitsLoadOnFirstUse` 在全懒的 Gear 上跑它，再让 8 个请求同时第一次用到它；CI 带 `-race`（`ci.yml` 的 `race: true`）。数据包与原始文件的构建程序在 `data/`：`go run ./data/build`（用法见 gearkit 的 README）。
- 要存数据的 Gear（launchpad `gears/README.md` 2.2 节；接口见 gearkit 的 README“存的数据”）加这几处，不存的不写：`gear.yaml` 的 `database: {postgres: 16, extensions: […]}`；`migrations/` 下的 SQL 文件，`gear.go` 用 `//go:embed migrations/*.sql` 导出 `var Migrations embed.FS`，`New` 用 `database.Open` 打开 `Config.Database`；`cmd/gear-tablefile/main.go` 的 `gearkit.Gear` 加 `Databases`；`gear_test.go` 的每个 Gear 用 `dbtest.New` 给自己的库，`bench/load` 与 `bench/` 里的程序用 `dbtest.Create`。
- 测试用发布了的数据包，不在每次运行时重建数据或重新生成表：要从代码或来源建出来的，缓存在临时目录之外、以输入的哈希为键；生成的文件是不是最新的，只在 `TestGeneratedCasesAreCurrent` 里比一次（calendar 的整套测试由此从 28.9 s 降到 1.8 s）。
- 比较分配次数的测试在 `-race` 下数不准（竞态检测时 `sync.Pool` 随机丢掉放回的对象）：这项比较放进一对文件，`//go:build !race` 的那份比，`//go:build race` 的那份只跳过这一项，其余照常跑。

功能目录分给这个 Gear 的功能：

- CSV 方言与编码探测：分隔符、引号、各种字符集与 BOM
- 大 CSV 流式读写
- Parquet、Arrow、Avro 读写

每个功能做到了哪一步、依据哪些标准与法规、五类候选找到了什么、比过哪些、选了哪个：[`candidates.yaml`](candidates.yaml)（写法见 devkit 的 README）。

## 候选与选择

结论（各项数字与五类候选见 [`candidates.yaml`](candidates.yaml)）：

- **只有自己写的实现通过适配、不计时的部分**（适配已定，不测）：
  - CSV 流式读、写：`encoding/csv` 只认双引号、没有转义符与位置，读只过 3/23、写 0/6；wildcsv 读 20/23，引号后跟文字、未闭合的引号是读不下去的错误，也没有写入；别的语言的实现要逐格跨边界交回 Go，跨一次比解析一格还贵。
  - Parquet 读、写：apache/arrow-go 的 pqarrow 读 parquet-testing 的 17 个文件 14 个一致，但初始化分配约 1.1 MB（超过 gearcheck 的总额度）并带进 gRPC；xitongsys/parquet-go 停止维护。页用 parquet-go/parquet-go 读写，模式映射、记录拼装与限额自己写；读出的格子与 pyarrow 26.0.1 逐个一致，写出的文件 pyarrow 读回一致。
  - Arrow IPC：apache/arrow-go 是 Go 里唯一的实现，自己写的建在它上面。
  - Avro：容器与二进制编码自己写。twmb/avro 把 map 当 Go 的 map，条目顺序随机，同一张表每次写出不同的字节（补了一个乱序 map 的用例，它只过 1/5）；hamba/avro 有三个未修的漏洞，local-timestamp 按主机时区换算；linkedin/goavro 不认 local-timestamp 与 zstd。
- **计时的部分**（按识别率比；读数见 `candidates.yaml`）：
  - 字符集探测：选自己写的。识别率最高（29/29；chardetng 28/29，不认不带 BOM 的 UTF-16；chardet 7.7.0 27/29；charset-normalizer 25/29；wlynxg/chardet 21/29）。每个文件 118 µs、123 µs CPU、分配 8.1 KB（按剖析改过之后；之前 252 µs、26.7 KB）。chardetng 快约 4 倍（原生 27–38 µs），但要编成 WASM 作为数据包发布；一个文件只探测一次，这点差距相对读文件可以忽略，所以也不把分类表预先生成成常量。chardetng 是差分参照（`tests/sources/chardetng-detect.json`）。
  - CSV 方言探测：选自己写的。自己写的、wildcsv、csv-nose 识别率都是 29/29（clevercsv、csv.Sniffer 26/29）。自己写的每个文件 45.5 µs、56 µs CPU、分配 17.6 KB，wildcsv 85 µs、150 µs CPU、94 KB；改之前自己写的每个候选方言都开一块 64 KiB 的缓冲，是 97 µs、234 µs CPU、283 KB。csv-nose 墙钟 77 µs，但 CPU 约 690 µs（多线程），还要 WASM 交付。wildcsv 是差分参照。
  - 读数的原始输出在 `bench/results/2026-12-19-8240384` 与 `bench/results/2026-12-19-663015f`（性能电源模式，别的程序约占 0.1 个核）。加载 147 µs：这个 Gear 没有加载单位。
- **什么时候该复测**：Go、parquet-go、arrow-go 或 twmb/avro 换大版本，或 chardetng、clevercsv 有新版本时；pyarrow、fastavro 换大版本时重跑 `tests/sources/reference.sh` 再看差别。

用 devkit 的 `gearbench` 量（用法与 `bench/` 的约定见 devkit 的 README），原始输出在 `bench/results/`；报“可以测了”之前跑 `gearbench -check <部分名>…`。`bench/` 的分工：

- `bench/cases`：每个部分的用例，`Sources[<部分名>] = cases.Source{…}`：`File` 是 `tests/cases/` 下的文件，`Select` 从中挑；要靠程序生成的写 `Generate`（Avro 读写另有一张 10 万行的生成表）。
- `bench/adapt/<候选>`：每个候选怎样调，`Prepare(用例) 输入` 与 `Run(输入) 结果`；计时的只有 `Run`。
- `bench/compare/parts.go`：每个部分的 `Part` 与候选；判定（`Check`）按部分：字符集按解出的文字，方言按分隔符、表头与引号，表按格子。
- `bench/footprint/<程序>/main.go`：每个计时的候选一个常驻内存程序，`baseline` 什么都不带。
- `bench/native.yaml`：别的语言按原生方式量的候选：chardetng（`bench/native/chardetng`，Rust，`Cargo.lock` 钉住），charset-normalizer、chardet、clevercsv、csv.Sniffer（`bench/native/detect.py`，`uv` 钉住版本），csv-nose（`bench/native/csvnose`，Rust）。

## 版本

Go 1.27.5。

## 许可证

Apache-2.0。
