# 005 · Swappi 兑换与通用交易结果核验实施计划

已确认 · [Spec](spec.md) · [Design](design.md) · [迭代流程](../../standards/workflow.md)

> 执行时使用 `superpowers:executing-plans` 逐项推进，用复选框记录进度。

**目标**　通过一个 PR 交付 Swappi 询价、兑换准备和通用单笔交易核验。

**架构与技术栈**　沿用 Go 1.25+、go-ethereum、官方 MCP Go SDK 和 Streamable HTTP。基础设施层读取链上数据，Service 负责核算、选路和交易准备，MCP 暴露工具。

## 任务与依赖

| 顺序 | 交付物 | 依赖 | 验收重点 |
|---|---|---|---|
| 1 | 扩展 `get_transaction_status` | 003 状态查询 | 实付网络费、退款、净收付及证据缺失 |
| 2 | Swappi 只读查询 | 现有 RPC 客户端 | 两网隔离、Pair 缓存、同区块聚合 |
| 3 | 询价与选路 | 2 | 两种报价方式、最多三跳、Router 复核 |
| 4 | 兑换准备 | 3、003 费用估算、004 授权 | 报价变化、授权不足、钱包请求 |
| 5 | MCP 工具接入 | 1、4 | 两个新工具、一个兼容扩展、错误脱敏 |
| 6 | 两网验收与 PR | 5 | [全部验收标准](spec.md#验收标准)、回归和独立评审 |

## 执行约束

- 遵守[安全红线](../../../AGENTS.md#安全红线)和[网络选择](../../architecture.md#网络选择)。只接受显式的 `1030` 或 `71`。金额用最小单位和 `big.Int`，不接收私钥或助记词，不签名、不广播。
- 任务 1 至 5 先写失败测试，运行对应命令确认失败原因，再实现并复跑至通过。按任务提交代码、测试和进度。下文路径均相对仓库根目录。
- 任务 1 至 5 使用模拟数据。任务 6 单列真实网络只读证据。计划确认前的合约探查和既有测试仅作参考。

## 开发清单

### 1. 通用交易核验

- [x] 扩充 `internal/service/transfer_test.go` 的模拟收据和交易，新增 `internal/service/transaction_status_test.go`、`internal/service/asset_changes_test.go`。保留原四种状态、确认数、safe 和 finalized 断言。运行 `go test ./internal/service -run 'Test(GetTransactionStatus|AssetChanges)' -count=1`。
- [x] 从 `internal/service/transfer.go` 提取 `TransactionService` 到 `internal/service/transaction_status.go`，保留旧调用入口转发。新增 `internal/infra/rpc/transaction.go` 解码交易、收据和 Trace，校验交易哈希、区块哈希和发起地址。
- [x] 在 `internal/service/asset_changes.go` 按[核验规则](design.md#通用收付核验)汇总净额。覆盖授权、自转、铸造、销毁、同币多笔、退款、合约创建、回滚子树与重名事件。Trace 超时或矛盾时保留 ERC-20 结果，CFX 净额标为未知。
- [x] 对照[状态表](design.md#按交易状态返回结果)断言 `from`、`networkFee`、`assetChanges` 的序列化。区分未上链时省略费用及收付、失败时空数组、未知金额 `null` 和已知零费用 `"0"`。
- [x] 复跑上述测试及 `go test ./internal/infra/rpc ./cmd/defi-mcp -count=1`，通过后提交 `feat: 核验单笔交易的实际网络费和资产净变化`。

<details><summary>接口与收据测试样例</summary>

```go
func NewTransactionService(source infrarpc.Caller) *TransactionService
func (s *TransactionService) GetTransactionStatus(ctx context.Context, chainID int, hash common.Hash) (TransactionStatus, error)

func TestGetTransactionStatusFailedFee(t *testing.T) {
    rpc := &fakeTransferRPC{}
    hash := common.HexToHash("0x1234")
    setRPCResponse(t, rpc, "eth_getTransactionReceipt", map[string]string{
        "transactionHash": hash.Hex(), "blockHash": common.HexToHash("0x20").Hex(),
        "from": common.HexToAddress("0x01").Hex(), "blockNumber": "0x10",
        "status": "0x0", "gasFee": "0x2a", "gasUsed": "0x1", "effectiveGasPrice": "0x2",
    })
    setRPCResponse(t, rpc, "eth_blockNumber", "0x10")
    got, err := NewTransactionService(rpc).GetTransactionStatus(t.Context(), 1030, hash)
    if err != nil || got.Status != "failed" || got.NetworkFee == nil || *got.NetworkFee != "42" {
        t.Fatalf("status=%+v err=%v", got, err)
    }
}
```

</details>

### 2. Swappi 只读查询

- [x] 在新包 `internal/infra/swappi/` 新增 `client_test.go`、`pairs_test.go`。用记录请求的 `infrarpc.Caller` 检查固定区块哈希、地址排序、缓存隔离与聚合次数。运行 `go test -race ./internal/infra/swappi -count=1`。
- [x] 新增 `client.go`、`multicall.go`，按[部署配置](design.md#报价与选路)逐链校验。固定 Router、Factory 和 Multicall3，限制聚合目标与 ABI。网络不匹配只停用对应网络的兑换。
- [x] 新增 `pairs.go`。实现启动预热、定时刷新、并发安全的地址缓存和按需补查。快照只含本区块的储备。验证零地址、空池、调用失败、返回截断、重组、刷新失败后保留已核实地址和取消刷新。
- [x] 复跑测试。确认补查最多增加一次聚合请求，聚合失败不拆成逐池 RPC。提交 `feat: 聚合读取 Swappi 交易池和储备`。

<details><summary>读取接口与缓存键测试样例</summary>

```go
func NewClient(source rpc.Caller) *Client
func (c *Client) Refresh(ctx context.Context, chainID int) error
func (c *Client) Snapshot(ctx context.Context, chainID int, in, out common.Address) (Snapshot, error)

func TestPairKey(t *testing.T) {
    f := common.HexToAddress("0x01")
    a, b := common.HexToAddress("0x02"), common.HexToAddress("0x03")
    k := pairKey(71, f, a, b)
    if k != pairKey(71, f, b, a) || k == pairKey(1030, f, a, b) || k == pairKey(71, a, a, b) {
        t.Fatal("pair order, chain or factory mismatch")
    }
}
```

`pairKey` 返回包含网络、Factory 和有序代币地址的可比较键。`Snapshot` 包含区块号、哈希、时间戳、当链候选集和各池两侧储备。

</details>

### 3. 询价与选路

- [x] 新增 `internal/infra/swappi/pricing_test.go`、`internal/service/swap_quote_test.go`。运行 `go test ./internal/infra/swappi ./internal/service -run 'Test(Swappi|QuoteSwap)' -count=1`。覆盖固定投入正推、固定产出逆推、极小金额、储备不足与整数边界。
- [x] 在 `internal/infra/swappi/pricing.go` 实现逐跳池公式和同区块 Router 复核。在 `internal/service/swap_quote.go` 定义 `SwapService`、报价输入和输出，基于任务 2 的快照执行[路径比较](design.md#路径比较)。区分无路径、流动性不足、RPC 失败与复核不符。
- [x] 验证两网最大路径数、首尾去重、同价选择、CFX 映射、白名单外代币和同名合约。覆盖价格影响恰好 15% 和相邻最小单位。高影响路径仍可最优，警告与其他风险共存。核对缓存全部命中及需补查时选路分别为 3、4 次 RPC。
- [x] 复跑测试，通过后提交 `feat: 支持 Swappi 单路径多跳询价`。

<details><summary>报价接口与双向池计算样例</summary>

```go
func (s *SwapService) QuoteSwap(ctx context.Context, req SwapQuoteRequest) (SwapQuoteResult, error)
func AmountOut(in, reserveIn, reserveOut *big.Int) (*big.Int, error)
func AmountIn(out, reserveIn, reserveOut *big.Int) (*big.Int, error)

func TestSwappiRoundTrip(t *testing.T) {
    x, y := big.NewInt(1000), big.NewInt(2000)
    out, err := AmountOut(big.NewInt(100), x, y)
    if err != nil || out.String() != "181" { t.Fatalf("out=%v err=%v", out, err) }
    in, err := AmountIn(out, x, y)
    if err != nil || in.String() != "100" { t.Fatalf("in=%v err=%v", in, err) }
}
```

`SwapQuoteRequest` 含网络、首尾资产和二选一的 `*big.Int` 金额。`SwapQuoteResult` 按[工具设计](design.md#mcp-接口)返回可回传的 `SwapQuote`、价格影响、时间和风险提示。

</details>

### 4. 兑换准备

- [x] 新增 `internal/service/swap_prepare_test.go`、`internal/infra/swappi/router_test.go`。运行 `go test ./internal/service ./internal/infra/swappi -run 'Test(PrepareSwap|SwapLimit|Router)' -count=1`。以同价、变好、变差和仅区块变化的报价验证[三种返回状态](design.md#报价保护与授权)。
- [x] 在 `internal/service/swap_prepare.go` 核对网络、协议、资产及固定金额后调用 `QuoteSwap`。只用复核所得路径构造交易。收付变化时先返回新报价，禁止用滑点跳过确认。
- [x] 复用 `internal/service/transaction.go` 的余额和费用方法、`approval.go` 的 `GetERC20Allowance`。从 `transfer.go` 共享 ERC-20 余额读取。测试当前额度 42、目标 1000 时授权参数为 `"1000"`，额度刚好足够时继续，读取失败时报错。授权后重试从询价开始，CFX 跳过授权。
- [x] 在 `internal/infra/swappi/router.go` 编码[六种调用](design.md#钱包请求)。解码核对 Router、收款人、整条路径、金额限制、`value` 和期限。验证滑点提示边界、成交恰好达到限值、超出一个最小单位、整数溢出与交易过期。
- [x] 验证余额刚好足够、差一个最小单位、CFX 不足以同时支付投入和预留费用、估算失败。仅通过全部检查才返回钱包请求。
- [x] 复跑测试及 `go test ./internal/service -count=1`，通过后提交 `feat: 复核 Swappi 报价并准备钱包兑换请求`。

<details><summary>准备接口与取整测试样例</summary>

```go
func (s *SwapService) PrepareSwap(ctx context.Context, chainID int, from common.Address, quote SwapQuote, slippageBps int) (SwapPreparation, error)
func swapLimit(quoted *big.Int, bps int, exactIn bool) (*big.Int, error)

func TestSwapLimit(t *testing.T) {
    for exactIn, want := range map[bool]string{true: "996", false: "1006"} {
        got, err := swapLimit(big.NewInt(1001), 50, exactIn)
        if err != nil || got.String() != want { t.Fatalf("exactIn=%t got=%v err=%v", exactIn, got, err) }
    }
}
```

`SwapPreparation` 按状态返回对应数据。验证三个状态均保留适用的风险提示，只有 `ready` 返回 `WalletRequest`。

</details>

### 5. MCP 工具接入

- [x] 新增 `cmd/defi-mcp/swap_mcp_test.go`、`transaction_mcp_test.go`，沿用 `approval_mcp_test.go` 的标准客户端与模拟 RPC。运行 `go test ./cmd/defi-mcp ./internal/mcp -count=1`。检查发现列表、只读声明、输入输出 Schema、结构化结果与文本 JSON 一致。
- [x] 新增 `internal/mcp/swap.go`、`transaction.go`，修改 `server.go`、`transfer.go` 和 `cmd/defi-mcp/main.go`。新入口注入任务 1 至 4 的服务，旧入口保持兼容。状态工具只注册一次。预热和刷新按链隔离，随进程上下文退出。
- [x] 按[工具规范](../../standards/mcp-tool-spec.md)测试错误脱敏。漏传滑点与显式零分开，非法网络、双金额、零金额、错误地址或外部调用数据均在 RPC 前拒绝。保留可操作的失败原因，避免 `transferErrors` 覆盖提示。
- [x] 串联 `quote_swap`、`prepare_swap`、`prepare_erc20_approval` 和授权后重试。验证状态查询兼容旧字段，错误响应无钱包请求或原始 RPC 错误。复跑测试，通过后提交 `feat: 接入兑换工具与通用交易核验`。

<details><summary>工具注册与缺少金额的测试样例</summary>

```go
func registerSwapTools(server *mcp.Server, swaps *service.SwapService)
func registerTransactionStatusTool(server *mcp.Server, transactions *service.TransactionService)

func TestSwapRejectsMissingAmount(t *testing.T) {
    session, ctx, cleanup := swapMCPClient(t)
    defer cleanup()
    got, err := session.CallTool(ctx, &mcp.CallToolParams{
        Name: "quote_swap", Arguments: map[string]any{
            "chainId": 1030, "tokenIn": "CFX", "tokenOut": "0xfe97e85d13abd9c1c33384e796f10b73905637ce",
        },
    })
    if err != nil || !got.IsError { t.Fatalf("result=%v err=%v", got, err) }
}
```

`swapMCPClient(t *testing.T) (*mcp.ClientSession, context.Context, func())` 在 `swap_mcp_test.go` 连接测试服务器的 `/mcp`，用可记录调用的模拟 RPC 验证无效请求未访问链。

</details>

### 6. 两网验收与 PR

- [x] 新增 `cmd/defi-mcp/swap_integration_test.go`、`transaction_integration_test.go`，使用 `integration` 构建标签。按 `internal/service/approval_integration_test.go` 的方式限定只读 RPC，逐网核验 `eth_chainId`。通过标准 MCP 客户端访问实际 HTTP 入口。
- [x] 两网分别核对固定投入与固定产出、三种兑换方向、直兑与中转。按返回的区块哈希独立调用 Router，比对路径上每跳金额。用公开地址验证余额、授权与估算，只解码钱包请求。
- [x] 用已有转账、授权、兑换和其他合约交易核对收据、标准日志和 Trace，包含失败交易和退款。对照 `gasFee` 与发起地址净额。记录网络、区块或交易哈希、命令和结果。缺少样本或节点能力时标明未验证范围及影响。
- [x] 执行以下命令。`gofmt` 和模块检查应无输出，静态检查、回归和构建均应通过。单独检查集成测试的跳过项。

```sh
gofmt -l .
go mod tidy -diff
go vet -tags=integration ./...
go test -race -count=1 ./...
go build ./...
go test -tags=integration -count=1 -v ./...
git diff --check
```

- [x] 同步 `README.md` 功能表，保持现有快速启动和测试入口精简。提交 `test: 补充两网兑换与交易核验的只读验收`。对照 Spec 和安全红线自审整个分支。
- [x] 从 `codex/005-swappi-swap` 向 `main` 创建[草稿 PR #14](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/14)，按[验收记录](../../standards/workflow.md#验收记录)逐项列出模拟和真实网络证据。独立评审、修复及复验结果见 PR。
- [ ] CI 通过后提交用户评审。用户批准 PR 和验收结果且[合并门禁](../../standards/workflow.md#合并门禁)全部满足后，再 squash 合并。保留 GitHub 默认标题中的 `(#14)`，核对 `main` 提交标题后按流程清理分支。
