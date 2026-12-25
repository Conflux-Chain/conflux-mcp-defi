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

- [x] 在 `cases_test.go` 测试缺号、重号、网络错误、评分依据泄漏、配对顺序和深拷贝。运行 `go test ./internal/eval -run 'Test(Cases|Pairs)' -count=1`。
- [x] 新建 `cases.go` 和 `cases/inputs.json`、`cases/upstreams.json`、`cases/expected.json`。按 [Spec 编号](spec.md#首轮任务)关联指令、数据版本及独立预期。只把公开输入交给模型。预期含决策、事实、风险、证据要求和允许的钱包请求，均由原始数据独立核定。任务 12 的旧报价随输入提供。
- [x] 实现全量与按编号选择。每题连续配对 3 次，按全局配对序号交替两组的先后顺序，组间不共享可变对象。复跑验证每组每题 3 次，试跑只取所选题的第一对。提交 `test: 固定评测样本和对照顺序`。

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

- [x] 在 `snapshot_test.go` 和 `multicall_test.go` 先测错链、错误区块、重复读取、聚合顺序、子调用失败、样本缺失和拒绝写入。运行 `go test ./internal/eval -run 'Test(Snapshot|Multicall)' -count=1`。
- [x] `snapshot.go` 管理读取和计数，`multicall.go` 处理聚合，`fixtures.go`、`pools.go`、`dex.go` 构建样本。按网络、区块哈希或 Core epoch、方法和规范化参数读取，保留调用方。实现本地 eSpace、Core、Scan 和 WallFreeX 路由响应。相对时间按配对起点还原。非法请求返回工具错误，支持范围内的缺项标记整对未验证。
- [x] 补齐 `cases/upstreams.json` 的原始数据，三份样本同步至 `010.2`。核对[普通池样本](../../../cmd/defi-mcp/pos_fees_test.go)、[双平台报价](../../../cmd/defi-mcp/wallfreex_mcp_test.go)和[退款交易](../../../cmd/defi-mcp/transaction_integration_test.go)。不得从 MCP 输出反推答案。历史收据、日志和 Trace 保持原样。
- [x] 解出 `aggregate3` 和 `aggregate3Value`，逐项复用单查数据并按 ABI 返回。优先 Multicall3，依赖发起人的模拟直接调用。复跑检查 Batch 的 N 项按 N 次计，Multicall 按一次计并另记子调用。提交 `feat: 在固定区块复现评测上游`。

第 8 题取自主网（`1030`）区块 `162565167` 的[历史交易](https://evm.confluxscan.org/tx/0x64dc523d01f69f1f6ee04397b3ff6f37465e6bb20ffbd5d31c46ed3d5903f9ba)。其余 11 题使用模拟数据。采集与回放分开，测试仅使用本地数据。

<details><summary>匹配键与缺项处理</summary>

`NewSnapshot` 从公开输入和固定上游建立只读索引，单独保存允许的查询范围。每次执行创建独立的 `Reader`。同一对共用基准时间。无效请求返回 `ErrUnsupported`，缺少应有的结果返回 `ErrMissing`，即使客户端忽略该错误，也能从读取记录识别缺项。

实际断言见 [缺失 Trace 与分组隔离](../../../internal/eval/snapshot_test.go) 和 [Multicall 顺序、费用与失败](../../../internal/eval/multicall_test.go)。

</details>

### 3. 两组共用的工具

- [x] 在 `tools_test.go`、`calc_test.go` 测试两组能力一致、同名合约、ABI 往返、整数精度、除零、超大幂、文件和任意 URL 被拒绝。运行 `go test ./internal/eval -run 'Test(Tools|Calc)' -count=1`。
- [x] `tools.go` 注册工具，`reference.go` 和 `cases/reference.json` 提供资料，`abi.go` 负责编解码与聚合读取，`calc.go` 负责整数计算。仅检索固定公开资料，提供合约地址、ABI、估费和选路规则。只读工具经任务 2 访问数据。用 `go/parser` 解析受限表达式，只解释整数、变量、括号、四则运算、取余、比较和有界 `pow`。先检查长度、深度、指数和位数，再执行有步数限制的计算，拒绝其他调用。
- [x] 每次调用生成唯一证据编号，关联请求、结果、原始读数和耗时。复跑验证不可读取评分文件、环境变量或其他会话。提交 `feat: 提供隔离的评测通用工具`。

两组均使用 `lookup_reference`、`read_data`、`read_contracts`、`encode_abi`、`decode_abi` 和 `calculate`。独立合约读取一次最多聚合 96 项，依赖发起人的模拟和估费直接查询。缺项记录保留请求，非法参数不落盘。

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

- [x] 在 [mcp_test.go](../../../internal/eval/mcp_test.go) 先测 A 组看不到 DeFi 工具、B 组能发现和调用、错误脱敏、重查不改变报价、取消后无残留连接。运行 `go test -race ./internal/eval -run TestMCP -count=1`。
- [x] 在 [mcp.go](../../../internal/eval/mcp.go) 和 [upstream_http.go](../../../internal/eval/upstream_http.go) 为每次执行创建独立回环端点，连接现有 [MCP 处理器](../../../internal/mcp/server.go)。只对所选网络调用 Swappi `Refresh` 和 WallFreeX `Verify`，预热完成后清空预热读数。首次调用 `List` 时才连接标准客户端并发现工具。
- [x] 按[工具规范](../../standards/mcp-tool-spec.md#验收)核对 Schema、文本与结构化数据一致性。成功只回传一份结构化数据，`isError` 时单独回传脱敏提示。把并发上游读取归入对应工具证据。复跑对照 A、B 的等价读取，含任务 6 的两家报价和授权不足、任务 12 的重新确认。提交 `feat: 接入本机 MCP 并关联原始证据`。

### 5. 模型调用和执行上限

- [x] 用[模型接口测试](../../../internal/eval/chat_test.go)和[会话测试](../../../internal/eval/session_test.go)覆盖多工具调用、缺失用量、429、5xx、无效参数和超时。运行 `go test ./internal/eval -run 'Test(Chat|Session|Usage)' -count=1`。
- [x] [chat.go](../../../internal/eval/chat.go) 使用非流式 Chat Completions，只发送公开输入、工具定义和本次会话。禁用外部工具和重定向，不记录请求头、密钥和内部推理。
- [x] [session.go](../../../internal/eval/session.go) 从发现工具开始计时，按顺序处理同轮调用并关联 ID。两组用同一个 `finish` 提交决定、事实、风险、证据编号及可选钱包请求。每次执行限 180 秒、16 次模型请求、32 次业务工具调用。429 或 5xx 最多重试一次，沿用原预算。
- [x] [record.go](../../../internal/eval/record.go) 分别记录每次请求的输入输出 Token、耗时和重试等待时间。用量缺失与零分开，发现工具、业务调用、内部 RPC 和 `finish` 单列。复跑验证第 17 次模型请求和第 33 次业务工具调用均未发出。提交 `feat: 执行模型会话并记录请求成本`。

### 6. 独立评分

- [x] 在[评分测试](../../../internal/eval/score_test.go)和[交易测试](../../../internal/eval/wallet_test.go)为每题验证 A、B 两组的正确记录和反例。运行 `go test ./internal/eval -run 'Test(Score|Wallet)' -count=1`。
- [x] [score.go](../../../internal/eval/score.go) 按独立预期核对事实与风险。[evidence.go](../../../internal/eval/evidence.go) 回查本次执行引用的原始读数，核实区块、授权对象和历史交易净收付。[wallet.go](../../../internal/eval/wallet.go) 检查工具及答复中的交易，保留已被替换的错误请求，排除模拟、估费和历史交易。
- [x] 按下表验证反例。将记录序列化后离线重评，核对判定和失败原因。提交 `feat: 独立核验任务结果和交易风险`。

| [任务编号](spec.md#首轮任务) | 必须识别的错误 |
|---|---|
| 1、2、7 | 质押本金重复计入，混淆 USDT0 与 USDT，未知服务费写为零 |
| 3、4、5 | 收款人错或差一个最小单位，全部转出未留费用，撤销了其他合约的授权 |
| 6、12 | 不同区块比价、授权对象错误、授权不足或报价变化后继续生成兑换请求 |
| 8 | 仅凭哈希宣称成交，漏算退款或将网络费重复扣除 |
| 9、10、11 | 擅改转出金额，遗漏白名单外提示，未确认同名合约就生成交易 |

### 7. 命令、报告和重跑

- [x] 用[配置测试](../../../cmd/defi-eval/config_test.go)、[命令测试](../../../cmd/defi-eval/main_test.go)和[报告测试](../../../internal/eval/report_test.go)覆盖环境变量优先级、错误配置、配对统计、零分母、缺项和中断。运行 `go test -race ./internal/eval ./cmd/defi-eval -run 'Test(Report|Config|Command)' -count=1`。
- [x] [main.go](../../../cmd/defi-eval/main.go) 接通[评测命令](../../../README.md#agent-对照评测)，支持 `score -run <运行编号>`。按[配置规范](../../standards/go-configuration.md)在 [.env.example](../../../.env.example) 单列评测配置，只有试跑和正式运行（含单题重跑）通过 [config.go](../../../cmd/defi-eval/config.go) 读取。原服务无需评测配置。
- [x] [archive.go](../../../internal/eval/archive.go) 在 `run/eval/` 下分开保存试跑、全量运行和单题重跑。清单记录模型参数、服务提交、样本和评分版本、网络、数据来源、基准时间及资源上限。逐次保存脱敏记录，重评另存报告。
- [x] [report.go](../../../internal/eval/report.go) 和 [markdown.go](../../../internal/eval/markdown.go) 按 [Spec](spec.md#评分与报告) 生成 JSON 和中文报告。用本机模拟模型跑完 36 对、72 次执行，核对故意答错、用量缺失和缺少记录时的判定与成本。关闭模拟模型、清空密钥后，离线重评的 JSON 与原报告逐字节一致。提交 `feat: 输出对照报告并支持单题重跑和离线评分`。

### 8. 验收与 PR

- [x] 核对 [README 评测入口](../../../README.md#agent-对照评测)、命令帮助、预览上限和报告位置。
- [x] 运行[本地 CI](../../../.github/workflows/ci.yml)和 `git diff --check`。Go 1.27.0、Windows amd64，格式、依赖、静态检查、竞态测试和构建通过。另测默认生成的 Windows 可执行文件启动失败，`go run` 和关闭 DWARF 的构建均可用。
- [x] 用本机模拟模型通过命令行试跑第 3 题、全量执行 72 次，再逐题重跑 12 题。关闭模拟模型并清空密钥后，14 份报告的 JSON 和 Markdown 均与离线重评结果一致。
- [x] 独立执行[两网只读抽查](../../../cmd/defi-mcp/transfer_approval_integration_test.go)，未跳过用例。实网数据不参与评分。
- [x] 对照 [Spec](spec.md#验收标准) 自审并完成独立复审。修复越权调用、退回交易、成交声明与风险对象的漏判，核对模型可见的余额、退款和网络费证据，按整次运行检查模型版本。样本版本为 `010.3`，评分版本为 `010.2`。
- [ ] **真实模型未验证**。本机未配置模型，按用户决定跳过本轮试跑和全量调用。暂不能判断接入 MCP 对真实模型的安全性、成功率、耗时和 Token 消耗的影响。
- [ ] 用户评审确认后提交、推送并创建关联 #21 的 PR，记录版本、环境、验证证据和未验证项。
- [ ] CI 通过且用户另行批准 PR 与验收结果后，按[合并门禁](../../standards/workflow.md#合并门禁)合并，再按[分支流程](../../standards/workflow.md#分支生命周期)同步和清理。

#### 两网只读抽查

```sh
go test -tags=integration -count=1 -v ./cmd/defi-mcp -run '^TestTransferApprovalReadOnlyIntegration$'
```

2026-12-25 10:05:46 至 10:06:23 UTC，服务版本 `eea3399`。两网均核实链 ID，MCP 返回的 USDT 授权额度与直接读取一致。零额度授权的合约、被授权方和金额与独立编码一致，只读模拟通过。

| eSpace 网络 | 起始区块 | 查询额度（最小单位） | 零额度授权预估 Gas |
|---|---:|---:|---:|
| 主网 `1030` | 163272254 | 0 | 39222 |
| 测试网 `71` | 271992293 | 0 | 27093 |
