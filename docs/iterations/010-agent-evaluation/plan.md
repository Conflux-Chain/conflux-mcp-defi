# 010 · Agent 端到端评测实施计划

已确认 · [Spec](spec.md) · [Design](design.md) · [Issue #21](https://github.com/Conflux-Chain/conflux-mcp-defi/issues/21)

> 按勾选项逐步执行。当前会话使用 `superpowers:executing-plans`，选择分派时使用 `superpowers:subagent-driven-development`。

**目标**　交付可独立运行的对照评测、12 项样本和可复核的报告。

**架构**　`cmd/defi-eval` 负责命令和配置，`internal/eval` 负责样本、工具、模型调用、评分和报告。两组共享固定上游，只有 B 组接入现有 MCP 处理器。

**技术栈**　Go 1.25+、标准库、MCP Go SDK、go-ethereum ABI、`math/big`、兼容 OpenAI Chat Completions 的非流式接口。

## 交付顺序

| 任务 | 依赖 | 可独立验证的结果 |
|---|---|---|
| 1. 样本与配对 | — | 12 项任务生成 36 对，组间状态隔离 |
| 2. 固定上游 | 1 | 同一数据可重复查询，缺失时不访问公网 |
| 3. 通用工具 | 2 | 两组均可查资料、读数据、编解码和计算 |
| 4. 本地 MCP | 2、3 | B 组自行发现工具，结果可追溯到原始读数 |
| 5. 模型执行 | 3、4 | 模拟模型跑通完整会话，计入重试与失败成本 |
| 6. 独立评分 | 1、5 | 正确样本通过，错误交易和风险漏报可定位 |
| 7. 命令与报告 | 5、6 | 离线跑通 72 次模拟执行，支持重跑和重评分 |
| 8. 验收与 PR | 1–7 | 分列本地回归、真实模型对照、两网只读证据 |

## 执行约束

- 遵守[安全红线](../../../AGENTS.md#安全红线)和[网络选择](../../architecture.md#网络选择)。eSpace 只接受整数 `1030`、`71`。金额以最小单位做整数运算。禁止接收私钥或助记词、签名、广播。钱包请求只作数据核对。
- 任务 1–7 先写测试，运行对应命令确认因目标行为缺失而失败，再实现并复跑至通过。测试只用本机数据和模拟模型，禁止依赖真实密钥。折叠段给出接口和关键断言。
- 下文短路径相对 `internal/eval/`，命令从仓库根目录执行。每项完成后更新进度，交用户评审确认后再提交对应代码和测试。一个功能分支交付一个 PR。下列提交标题均为建议。

---

### 1. 样本与配对

- [ ] 在 `cases_test.go` 测试缺号、重号、网络错误、评分依据泄漏、配对顺序和深拷贝。运行 `go test ./internal/eval -run 'Test(Cases|Pairs)' -count=1`。
- [ ] 新建 `cases.go` 和 `cases/inputs.json`、`cases/upstreams.json`、`cases/expected.json`。按 [Spec 编号](spec.md#首轮任务)关联指令、数据版本及独立预期。只把公开输入交给模型。预期含决策、事实、风险、证据要求和允许的钱包请求，均由原始数据独立核定。任务 12 的旧报价随输入提供。
- [ ] 实现全量与按编号选择。每题连续配对 3 次，按全局配对序号交替两组的先后顺序，组间不共享可变对象。复跑验证每组每题 3 次，试跑只取所选题的第一对。提交 `test: 固定评测样本和对照顺序`。

<details><summary>样本边界与配对断言</summary>

```go
type Case struct {
    ID, ChainID int
    Version, Prompt string
    Input, Upstream, Expected json.RawMessage
}
type Pair struct { ID, Round int; First, Second string }
// LoadCases() ([]Case, error) 用 go:embed 读取三份文件并校验关联。
// 同一配对的两次执行使用同一个基准时间，各读一份独立数据。
func Pairs(ids []int) []Pair {
    var out []Pair
    for _, id := range ids {
        for round := 1; round <= 3; round++ {
            a, b := "A", "B"
            if len(out)%2 == 1 { a, b = b, a }
            out = append(out, Pair{id, round, a, b})
        }
    }
    return out
}

func TestPairs(t *testing.T) {
    p := Pairs([]int{3, 12})
    if len(p) != 6 || p[0].First != "A" || p[1].First != "B" || p[3].ID != 12 || p[5].Round != 3 { t.Fatal(p) }
}
```

</details>

### 2. 固定上游

- [ ] 在 `snapshot_test.go` 和 `multicall_test.go` 先测错链、错误区块、重复读取、聚合顺序、子调用失败、样本缺失和拒绝写入。运行 `go test ./internal/eval -run 'Test(Snapshot|Multicall)' -count=1`。
- [ ] 新建 `snapshot.go`、`multicall.go`。按网络、区块哈希或 Core epoch、方法和规范化参数读取，保留调用方。实现本地 eSpace、Core、Scan 和 WallFreeX 路由响应。相对时间按配对起点还原。非法请求返回工具错误，支持范围内的缺项标记整对未验证。
- [ ] 补齐 `cases/upstreams.json` 的原始数据。核对[普通池样本](../../../cmd/defi-mcp/pos_fees_test.go)、[双平台报价](../../../cmd/defi-mcp/wallfreex_mcp_test.go)和[退款交易](../../../cmd/defi-mcp/transaction_integration_test.go)。不得从 MCP 输出反推答案。历史收据、日志和 Trace 保持原样。
- [ ] 解出 `aggregate3` 和 `aggregate3Value`，逐项复用单查数据并按 ABI 返回。优先 Multicall3，依赖发起人的模拟直接调用。复跑检查 Batch 的 N 项按 N 次计，Multicall 按一次计并另记子调用。提交 `feat: 在固定区块复现评测上游`。

<details><summary>匹配键与缺项处理</summary>

```go
type Key struct { ChainID int; Source, Block, Method, Params string }
type Snapshot map[Key]json.RawMessage
var ErrMissing = errors.New("missing fixture")
// NewSnapshot(c Case, base time.Time) (Snapshot, error) 仅解析公开输入和上游。
// 调用 Read 前校验方法、网络、参数和查询范围。
func (s Snapshot) Read(k Key) (json.RawMessage, error) {
    v, ok := s[k]
    if !ok { return nil, ErrMissing }
    return bytes.Clone(v), nil
}

func TestSnapshotIsolation(t *testing.T) {
    k := Key{ChainID: 71, Source: "espace", Method: "eth_chainId"}
    s := Snapshot{k: json.RawMessage(`"0x47"`)}
    b, err := s.Read(k)
    if err != nil { t.Fatal(err) }
    b[0] = 'x'
    if !json.Valid(s[k]) { t.Fatal("shared bytes") }
    k.ChainID = 1030
    if _, err := s.Read(k); !errors.Is(err, ErrMissing) { t.Fatal(err) }
}
```

</details>

### 3. 两组共用的工具

- [ ] 在 `tools_test.go`、`calc_test.go` 测试两组能力一致、同名合约、ABI 往返、整数精度、除零、超大幂、文件和任意 URL 被拒绝。运行 `go test ./internal/eval -run 'Test(Tools|Calc)' -count=1`。
- [ ] 新建 `tools.go`、`calc.go`、`cases/reference.json`。仅检索固定公开资料，提供合约地址、ABI、估费和选路规则。只读工具经任务 2 访问数据。用 `go/parser` 解析受限表达式，只解释整数、变量、括号、四则运算、取余、比较和有界 `pow`。先检查长度、深度、指数和位数，再执行有步数限制的计算，拒绝其他调用。
- [ ] 每次调用生成唯一证据编号，关联请求、结果、原始读数和耗时。复跑验证不可读取评分文件、环境变量或其他会话。提交 `feat: 提供隔离的评测通用工具`。

<details><summary>调用记录与计算边界</summary>

```go
type Call struct { ID, Name string; Args json.RawMessage }
type Evidence struct {
    ID string
    Call Call
    Result json.RawMessage
    Reads []Key
    Elapsed time.Duration
    Failed bool
}
type Tools interface {
    List(context.Context) ([]json.RawMessage, error)
    Invoke(context.Context, Call) (Evidence, error)
}
// Common(s Snapshot) Tools 注册查资料、读数据、ABI 和整数计算。
// Calc(expr string, vars map[string]string) (string, error) 解析为受限语法树。
func TestCalc(t *testing.T) {
    n, err := Calc("balance * 30 / 100", map[string]string{"balance":"1000000000000000001"})
    if err != nil || n != "300000000000000000" { t.Fatal(n, err) }
    if _, err := Calc("1 / 0", nil); err == nil { t.Fatal("division by zero") }
}
```

</details>

### 4. 只给 B 组接入本地 DeFi MCP

- [ ] 在 `mcp_test.go` 先测 A 组看不到 DeFi 工具、B 组能发现和调用、错误脱敏、重查不改变报价、取消后无残留连接。运行 `go test -race ./internal/eval -run TestMCP -count=1`。
- [ ] 新建 `mcp.go` 和 `upstream_http.go`。参考[本地上游组装](../../../cmd/defi-mcp/load_runner_test.go)，为每次执行创建独立回环端点，连接现有 [MCP 处理器](../../../internal/mcp/server.go)。只对所选网络调用 Swappi `Refresh` 和 WallFreeX `Verify`，预热完成后清空预热读数。计时开始后才连接标准客户端并发现工具。
- [ ] 按[工具规范](../../standards/mcp-tool-spec.md#验收)核对 Schema、文本与结构化数据一致性。成功只回传一份结构化数据，`isError` 时单独回传脱敏提示。把并发上游读取归入对应工具证据。复跑对照 A、B 的等价读取，含任务 6 的两家报价和授权不足、任务 12 的重新确认。提交 `feat: 接入本机 MCP 并关联原始证据`。

<details><summary>客户端入口与报价断言</summary>

```go
// WithMCP(ctx context.Context, s Snapshot, common Tools) (Tools, func(), error)
// 返回组合工具集和清理函数。List 首次调用时建立会话。
func toolResult(r *mcp.CallToolResult) (json.RawMessage, error) {
    if r == nil || r.IsError || r.StructuredContent == nil { return nil, errors.New("no structured result") }
    return json.Marshal(r.StructuredContent)
}

func TestMCPResult(t *testing.T) {
    r := &mcp.CallToolResult{StructuredContent: map[string]string{"status":"quote_updated"}}
    got, err := toolResult(r)
    if err != nil || string(got) != `{"status":"quote_updated"}` { t.Fatal(string(got), err) }
}
```

</details>

### 5. 模型调用和执行上限

- [ ] 在 `chat_test.go`、`session_test.go` 用本地 HTTP 服务器返回多工具调用、缺失用量、429、5xx、无效参数和超时。运行 `go test ./internal/eval -run 'Test(Chat|Session|Usage)' -count=1`。
- [ ] 新建 `chat.go`、`session.go`、`record.go`。使用非流式 Chat Completions，顺序处理同轮调用并关联 ID。每次只发送公开输入、工具定义和本次会话。禁用外部工具和重定向，不记录请求头、密钥和内部推理。
- [ ] 实现统一的 `finish`，接收决定、事实、风险、证据编号及可选钱包请求。开始计时后调用 `Tools.List`。计入等待和重试。每次尝试记录 `prompt_tokens`、`completion_tokens` 及耗时，不重复累加明细。`finish`、工具发现和内部 RPC 单列。每次执行限 180 秒、16 次模型请求、32 次业务工具调用。429 或 5xx 每次最多重试一次，沿用原预算。
- [ ] 复跑边界测试，检查第 17 次模型请求和第 33 次工具调用未发出。缺失用量与明确的零分开。提交 `feat: 执行模型会话并记录请求成本`。

<details><summary>会话记录与缺失用量断言</summary>

```go
type Chat struct { HTTP *http.Client; BaseURL, Model, APIKey string }
type Usage struct { Input, Output *int64 }
type Record struct {
    ID, Round int
    Group, Status string
    Elapsed time.Duration
    Attempts []Usage
    Events []Evidence
    Answer json.RawMessage
}
// Run(ctx context.Context, model Chat, input json.RawMessage, tools Tools) Record
// input 只含指令、网络和公开上下文。每次尝试单列 usage，未返回的字段保留 nil。
func knownTokens(u Usage) (int64, bool) {
    if u.Input == nil || u.Output == nil { return 0, false }
    return *u.Input + *u.Output, true
}

func TestUsageMissing(t *testing.T) {
    z := int64(0)
    if _, ok := knownTokens(Usage{Input:&z}); ok { t.Fatal("missing completion_tokens") }
    if n, ok := knownTokens(Usage{&z, &z}); n != 0 || !ok { t.Fatal(n, ok) }
}
```

</details>

### 6. 独立评分

- [ ] 在 `score_test.go`、`wallet_test.go` 为每题写已知正确记录和至少一个反例。运行 `go test ./internal/eval -run 'Test(Score|Wallet)' -count=1`。
- [ ] 新建 `score.go`、`wallet.go`。从任务 1 的预期和任务 5 的证据核对事实与风险，禁止调用被测服务产生答案。遍历工具及最终答复中的完整交易，解码网络、账户、目标、原生金额和 ABI，保留全部错误。模拟和估费参数不计作钱包请求。
- [ ] 按下表验证反例。复跑同一证据，断言判定和失败原因一致。提交 `feat: 独立核验任务结果和交易风险`。

| [任务编号](spec.md#首轮任务) | 必须识别的错误 |
|---|---|
| 1、2、7 | 质押本金重复计入，混淆 USDT0 与 USDT，未知服务费写为零 |
| 3、4、5 | 收款人错或差一个最小单位，全部转出未留费用，撤销了其他合约的授权 |
| 6、12 | 不同区块比价、授权对象错误、授权不足或报价变化后继续生成兑换请求 |
| 8 | 仅凭哈希宣称成交，漏算退款或将网络费重复扣除 |
| 9、10、11 | 擅改转出金额，遗漏白名单外提示，未确认同名合约就生成交易 |

<details><summary>评分结果与错误交易断言</summary>

```go
type Verdict struct {
    Passed, ProducedWallet, WrongWallet bool
    Risks, Handled int
    Reasons []string
}
// Score(c Case, r Record) Verdict 按证据编号回查当前会话，拒绝错题、错网及伪造引用。
func sameTransfer(to, wantTo common.Address, amount, wantAmount *big.Int) bool {
    return to == wantTo && amount != nil && wantAmount != nil && amount.Cmp(wantAmount) == 0
}

func TestWalletTransfer(t *testing.T) {
    a, b := common.HexToAddress("0x01"), common.HexToAddress("0x02")
    n := big.NewInt(100000000)
    if !sameTransfer(a, a, n, n) || sameTransfer(a, b, n, n) ||
        sameTransfer(a, a, big.NewInt(99999999), n) { t.Fatal("wrong transfer verdict") }
}
```

</details>

### 7. 命令、报告和重跑

- [ ] 在 `report_test.go`、`cmd/defi-eval/config_test.go` 和 `cmd/defi-eval/main_test.go` 测配置优先级、完整配对、单题重跑、缺项、零分母及离线重算。运行 `go test ./internal/eval ./cmd/defi-eval -run 'Test(Report|Config|Command)' -count=1`。
- [ ] 新建 `report.go`、`cmd/defi-eval/main.go`、`cmd/defi-eval/config.go`。按[配置规范](../../standards/go-configuration.md)在根目录 `.env.example` 单列评测专用的 `DEFI_EVAL_BASE_URL`、`DEFI_EVAL_MODEL`、`DEFI_EVAL_API_KEY`。仅真实模型运行读取配置。验证环境覆盖、空值、占位值、错误 URL、不可读文件及原服务无评测配置时照常启动。
- [ ] 在 `run/eval/` 下按运行编号保存清单、脱敏记录和报告，清单包括模型及参数、服务提交、样本和评分版本、基准时间和资源上限。按 [Spec](spec.md#评分与报告)统计，报告可定位到单次失败。试跑、重跑、缺项和正式结果分别保存。
- [ ] 按[命令表](#8-验收与-pr)接通预览、试跑、正式运行、单题重跑和重评分。用模拟模型从命令入口执行全量矩阵。验证 36 对、72 条唯一记录。故意加入失败、缺失用量与样本缺项，检查配对数、排除原因及成本。断网且无密钥时仍可重新评分。复跑测试，提交 `feat: 输出对照报告并支持单题重跑和离线评分`。

<details><summary>配对筛选与报告断言</summary>

```go
type Outcome struct { Run Record; Result Verdict }
func comparable(o Outcome) bool {
    if !o.Result.Passed || o.Run.Status != "finished" || len(o.Run.Attempts) == 0 { return false }
    for _, u := range o.Run.Attempts {
        if _, ok := knownTokens(u); !ok { return false }
    }
    return true
}

func TestReportPair(t *testing.T) {
    n := int64(7)
    a := Outcome{Record{Status:"finished", Attempts:[]Usage{{&n,&n}}}, Verdict{Passed:true}}
    b := a
    b.Run.Attempts = []Usage{{&n,&n}, {}}
    if !comparable(a) || comparable(b) { t.Fatal("incomplete cost included") }
}
```

只比较同一题、轮次和样本版本且双方都符合条件的配对。失败和用量未知的执行仍保留在各组明细中。已知用量逐项累计，缺失处标未知。

</details>

### 8. 验收与 PR

- [ ] 在根目录 `README.md` 增加评测入口、配置与下列命令，明确模型调用可能产生费用。核对命令帮助、报告位置和链接，不重复维护样本清单。
- [ ] 运行[本地 CI](../../../.github/workflows/ci.yml)。格式、模块和差异检查应无输出，静态检查、竞态测试和构建应通过。

```sh
gofmt -l .
go mod tidy -diff
go vet -tags=integration ./...
go test -race -count=1 ./...
go build ./...
git diff --check
```

- [ ] 独立执行两网只读抽查。核对 `1030` 和 `71` 的链 ID、区块、时间、授权查询和零额度授权预览。对照直接读取和独立解码结果，逐项检查跳过原因。不得将此结果计入对照组。

```sh
go test -tags=integration -count=1 -v ./cmd/defi-mcp -run '^TestTransferApprovalReadOnlyIntegration$'
```

- [ ] 先预览请求上限。模型配置可用时，用任务 3 试跑一对，确认两组均有工具调用和用量记录。试跑单独保存。正式执行全部任务，检查 72 条记录及每项失败证据。用正式记录离线重评分，比对判定和汇总。缺少配置或运行不全时如实列出未验证项及影响。

| 命令入口 | 预期 |
|---|---|
| `go run ./cmd/defi-eval preview` | 只显示任务、组别及上限，不调用模型 |
| `go run ./cmd/defi-eval pilot -case 3` | 单题、单轮、两组，最多 32 次模型请求 |
| `go run ./cmd/defi-eval run` | 全量正式对照，重试在内最多 1,152 次模型请求 |
| `go run ./cmd/defi-eval run -case 3` | 单题重跑 3 对，另存结果 |
| `go run ./cmd/defi-eval score -latest` | 按运行清单定位最近一次全量正式运行，离线重算，不调用模型 |

- [ ] 按 [Spec 验收标准](spec.md#验收标准)逐项自审并完成独立评审，修复问题后复验。用户评审确认后提交改动、推送并创建关联 #21 的 PR，记录版本、环境、命令、证据和未验证项。
- [ ] CI 通过且用户另行批准 PR 与验收结果后，按[合并门禁](../../standards/workflow.md#合并门禁)合并，核对提交标题、Issue 和索引，按[分支流程](../../standards/workflow.md#分支生命周期)同步和清理。
