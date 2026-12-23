# 007 · PoS Pool 与资产总览实施计划

已确认 · [Spec](spec.md) · [Design](design.md) · [迭代流程](../../standards/workflow.md)

> 默认使用 `superpowers:executing-plans` 在当前会话逐项执行。若用户选择分派任务，改用 `superpowers:subagent-driven-development`。完成一步勾选一步。

**目标**　一个 PR 交付两类矿池列表、普通池仓位与四种操作准备，补全资产总览，复用单笔交易核验。

**架构**　基础设施层读取合约和索引数据。Service 共用仓位核算，分别生成交易预览和资产估值。MCP 负责校验、工具注册和结果展示。

**技术栈**　Go 1.25+、go-ethereum、官方 MCP Go SDK、Streamable HTTP。

## 任务与依赖

| 顺序 | 交付物 | 依赖 | 关键验证 |
|---|---|---|---|
| 1 | 白名单、部署和每票金额核验 | 006 的 RPC 层 | 两网隔离、真实仓位与只读模拟分开 |
| 2 | 矿池列表、年化和服务费 | 1 | 桥地址关联、口径、单项未知 |
| 3 | 普通池仓位和操作上限 | 1、2 | 同区块聚合、锁定重叠、可支付资金 |
| 4 | 钱包与协议资产总览 | 3 | 余额去重、估值、失败边界 |
| 5 | 四种操作准备与收付核验 | 3 | 最大金额、费用、解锁时间、钱包请求 |
| 6 | MCP 接入与兼容性 | 2、4、5 | 工具发现、参数、错误、旧工具回归 |
| 7 | 两网验收和 PR | 6 | [17 项验收](#验收对照)、CI、独立评审 |

## 执行约束

- 遵守[安全红线](../../../AGENTS.md#安全红线)和[网络选择规则](../../architecture.md#网络选择)。工具只接受 eSpace `1030`、`71`。Core Space 仅补充主网列表的公开指标。禁止接收私钥或助记词、签名或广播交易。
- CFX 金额用 Drip 和 `big.Int`。[仓位返回的票数](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/contract/contracts/interfaces/IPoSPool.sol#L15-L22)与金额均按 `uint256` 校验，编码本金操作前检查票数能否放入 `uint64`。估值和比率用精确分数，输出时舍入。
- 任务 1–6 先写测试并运行，核对失败原因，再实现并复跑至通过。每项提交对应代码、测试和计划进度。下文路径相对仓库根目录，同一段的短文件名沿用前述目录。
- 任务 7 通过标准客户端访问实际 `/mcp`。设计调研样本只作参考，按本轮代码重新取证。

## 开发清单

### 1. 白名单和每票金额

- [x] 新增 `internal/infra/pospool/deployment_test.go`、`unit_test.go`，扩展 `internal/infra/rpc/multicall_test.go`。模拟重复地址、错链、合约缺失、每票金额变更、两次模拟都成功或都失败、批次截断和金额溢出。
- [x] 运行 `go test -race -count=1 ./internal/infra/rpc ./internal/infra/pospool`，确认缺少按链选池和带金额的只读模拟。
- [x] 新增 `internal/infra/pospool/deployment.go`、`abi.go`，按[普通池](design.md#普通池合约与期限)和[流动性质押池](design.md#流动性质押凭证)维护清单，区分入口与凭证地址。校验链 ID 和部署。测试主网 5 池、测试网 2 池，单池查询只依赖选定池。
- [x] 扩展 `internal/infra/rpc/multicall.go`，为 `aggregate3Value` 编码每项金额并校验总和，复用 `Result3` 的规范编码检查。新增 `internal/infra/pospool/unit.go`，按[每票金额核验](design.md#每票金额核验)在固定哈希模拟正反例。仅允许已选普通池和固定方法。
- [x] 复跑测试及 `go test -count=1 ./internal/infra/swappi ./internal/infra/wallfreex`。核对空清单跳过、多个池合并为一次模拟，失败不拆成逐池请求。提交 `feat: 核验两网 PoS Pool 部署和每票金额`。

<details><summary>部署接口与网络隔离测试</summary>

```go
// internal/infra/pospool
type Pool struct {
    Address, ReceiptToken common.Address
    Name, Type, Symbol string
    Decimals uint8
    Unit *big.Int // 普通池每票 Drip
}
type Client struct { source rpc.Caller }
func NewClient(source rpc.Caller) *Client
func Pools(chainID int) ([]Pool, error)
func (c *Client) VerifyUnits(ctx context.Context, chainID int, block rpc.Block, pools []Pool) error

func TestPoolsByNetwork(t *testing.T) {
    for id, want := range map[int]int{1030: 5, 71: 2} {
        pools, err := Pools(id)
        if err != nil || len(pools) != want { t.Fatal(id, pools, err) }
        seen := map[common.Address]bool{}
        for _, p := range pools {
            if p.Address == (common.Address{}) || seen[p.Address] { t.Fatal(id, p) }
            seen[p.Address] = true
        }
    }
    if _, err := Pools(1029); err == nil { t.Fatal("accepted Core chain ID") }
}
```

</details>

### 2. 矿池列表与指标

- [x] 新增 `internal/infra/pospool/rates_test.go`、`core_test.go` 和 `internal/service/pos_pools_test.go`。扩展 `cmd/defi-mcp/config_test.go`，用模拟 RPC 校验目标地址、方法、epoch 及配置优先级。
- [x] 运行 `go test -count=1 ./internal/infra/pospool ./internal/service ./cmd/defi-mcp -run 'Test(PoS|Core|ServiceConfig)'`，确认缺少费率读取与配置。
- [x] 按[配置规范](../../standards/go-configuration.md)更新 `.env.example`、`cmd/defi-mcp/config.go`。用 `configValue` 和 `validateHTTPURL` 加载[可选主网 Core RPC](design.md#服务分层与配置)，测试缺省、示例、文件、环境覆盖、空值和非法 URL。
- [x] 新增 `internal/infra/pospool/rates.go`、`core.go`，在后者定义 `CoreClient`。eSpace 指标允许独立失败。Core 客户端限时读取 `cfx_getStatus`、`cfx_epochNumber`、`cfx_call`，按[桥和上游池](design.md#补充读取-core-space-费率)交叉核对，不接收用户地址。测试网不调用该客户端。
- [x] 新增 `internal/service/pos_pools.go`、`pos_rates.go`。按白名单顺序返回名称、类型、入口、凭证、支持能力和[费率字段](design.md#矿池收益率和服务费)。校验年化基数和各层分成，按 PHX V2 公式复利换算。核实不了的单项为未知，不以历史样本填充。
- [x] 复跑测试，对比连续两次费率变化。验证 PHX 两座桥分成不同、SHUI 默认值、Nucleon 来源缺失、超时、链 ID 不符和整批失败时保留列表。提交 `feat: 查询 PoS Pool 列表和可核实的收益指标`。

<details><summary>服务入口和分成测试</summary>

```go
// internal/service，PoSService 保存 eSpace 读取客户端、估费来源和可选的 Core 指标客户端。
// PoolList 包含 ChainID 和按设计映射的 Pools 数组。
func NewPoSService(source rpc.Caller, core *pospool.CoreClient) *PoSService
func (s *PoSService) ListPoSPools(ctx context.Context, chainID int) (PoolList, error)

// 两层比例均已校验为 [0,1] 的精确分数，未知层传 nil。
func feePercent(upstream, downstream *big.Rat) *big.Rat {
    if upstream == nil || downstream == nil { return nil }
    share := new(big.Rat).Mul(upstream, downstream)
    fee := new(big.Rat).Sub(big.NewRat(1, 1), share)
    return fee.Mul(fee, big.NewRat(100, 1))
}

func TestPoSFee(t *testing.T) {
    share := big.NewRat(9200, 10000)
    got := feePercent(share, big.NewRat(1, 1))
    if got == nil || got.Cmp(big.NewRat(8, 1)) != 0 { t.Fatal(got) }
    if feePercent(share, nil) != nil { t.Fatal("unknown bridge fee") }
}
```

</details>

### 3. 仓位读取和操作上限

- [x] 新增 `internal/infra/pospool/positions_test.go`、`internal/service/pos_positions_test.go`，扩展 `internal/infra/rpc/block_test.go`。记录请求的区块、目标、调用顺序和次数。模拟重组、单项回退、空数据、票数矛盾及父请求取消。
- [x] 运行 `go test -race -count=1 ./internal/infra/rpc ./internal/infra/pospool ./internal/service -run 'Test(Block|PoS)'`，确认缺少指定高度复查和仓位计算。
- [x] 扩展 `internal/infra/rpc/block.go` 支持按高度查询和末次哈希复查。新增 `internal/infra/pospool/positions.go`。按[聚合表](design.md#仓位读取与核算)构造两种读取，验证主链、响应数量、各 ABI 字段和每票金额。全网仓位 8 项、单池 4 项、总览 5 项。
- [x] 新增 `internal/service/pos_positions.go`。按[个人仓位](design.md#个人仓位)将三阶段票数换算为本金。治理锁定向上取整，池内可支付金额向下取整。个人明细与总览共用本金核算，总览不读取操作上限。
- [x] 复跑测试，核对重叠限制、治理锁定多 1 Drip、资金刚好差 1 Drip、超出 64 位的票数、单池选择与全量失败。确认零本金有收益时仍返回仓位，跳过每票金额模拟。提交 `feat: 聚合查询普通池仓位与操作上限`。

<details><summary>仓位接口与重叠限制测试</summary>

```go
// internal/service，nil pool 选择全部普通池，Positions 返回 ChainID、账户、区块和仓位数组。
func (s *PoSService) GetPoSPoolPositions(ctx context.Context, chainID int, account common.Address, pool *common.Address) (Positions, error)
type PoSBalances struct {
    Block rpc.Block
    Wallet, Principal, Rewards *big.Int
}
func (s *PoSService) OverviewBalances(ctx context.Context, chainID int, account common.Address) (PoSBalances, error)

// 已校验 available、matured 和按治理锁定向上折算的保留票数。
func unstakeVotes(available, matured, reserved *big.Int) *big.Int {
    if reserved.Cmp(available) >= 0 { return new(big.Int) }
    free := new(big.Int).Sub(available, reserved)
    if free.Cmp(matured) > 0 { return free.Set(matured) }
    return free
}

func TestPoSOverlap(t *testing.T) {
    n := big.NewInt
    if got := unstakeVotes(n(5), n(3), n(2)); got.Cmp(n(3)) != 0 { t.Fatal(got) }
    if got := unstakeVotes(n(5), n(3), n(6)); got.Sign() != 0 { t.Fatal(got) }
}
```

</details>

### 4. 资产总览

- [x] 修改 `internal/service/asset_test.go`、`cmd/defi-mcp/mcp_test.go`。用模拟快照替换“Scan 无原生币就补零”的旧断言，覆盖索引滞后、缺价、零仓位、重复凭证和仓位读取失败。
- [x] 运行 `go test -count=1 ./internal/service ./cmd/defi-mcp -run TestAsset`，确认合计尚未包含协议资产。
- [x] 修改 `internal/service/asset.go`，新增 `asset_pos.go`。注入任务 3 的 `OverviewBalances`。以快照覆盖 CFX 数量，Scan 提供 ERC-20、报价和索引覆盖提示。共用 CFX 价格，分开累计钱包与总估值，最后调用 `formatRat`。按[返回结构](design.md#资产总览返回结构)输出两类协议资产和各自来源。
- [x] 修改 `cmd/defi-mcp/main.go`，在 RPC 客户端就绪后组装 PoS 服务并注入资产服务。Core 客户端只在列表查询时访问网络，随服务关闭。同步 `internal/mcp/asset.go` 的说明和错误提示。仓位服务不可用、单池异常或 Scan 持仓失败时不返回部分总览。
- [x] 复跑测试，检查提取和领取前后总额只差实际费用的估值。验证缺价仅影响估值，流动凭证只计入钱包。提交 `feat: 在资产总览汇总普通池本金和待领取收益`。

<details><summary>快照依赖和估值测试</summary>

```go
// internal/service，生产传入任务 3 的 *PoSService
type PoSBalanceSource interface {
    OverviewBalances(context.Context, int, common.Address) (PoSBalances, error)
}
func NewAssetService(source scan.AssetSource, pools PoSBalanceSource) *AssetService

type fixedPoS struct{ PoSBalances }
func (f fixedPoS) OverviewBalances(context.Context, int, common.Address) (PoSBalances, error) {
    return f.PoSBalances, nil
}

func TestAssetPoSTotal(t *testing.T) {
    drip := func(n int64) *big.Int { return new(big.Int).Mul(big.NewInt(n), big.NewInt(1_000_000_000_000_000_000)) }
    now := time.Now().UTC()
    src := &fakeAssetSource{assets: []scan.AccountToken{{
        Type: "native", Decimals: 18, Amount: drip(5500).String(),
        PriceInUSDT: "0.5", PriceSource: "test", PriceUpdatedAt: now.Format(time.RFC3339),
    }}}
    chain := fixedPoS{PoSBalances{
        Block: rpc.Block{Number: 16, Hash: common.HexToHash("0x10"), Timestamp: uint64(now.Unix())},
        Wallet: drip(500), Principal: drip(5000), Rewards: drip(25),
    }}
    got, err := NewAssetService(src, chain).GetAssetOverview(t.Context(), 1030, common.HexToAddress("0x1").Hex())
    if err != nil || got.WalletTotalQuote != "250" || got.TotalQuote != "2762.5" ||
        len(got.ProtocolAssets) != 2 { t.Fatal(got, err) }
}
```

</details>

### 5. 操作准备与执行结果

- [x] 新增 `internal/infra/pospool/transaction_test.go` 和 `internal/service/pos_prepare_test.go`。扩展 `internal/service/asset_changes_test.go`、`transaction_status_test.go`。准备可解码的四种调用、模拟余额、Gas、收据和 Trace。
- [x] 运行 `go test -count=1 ./internal/infra/pospool ./internal/service -run 'Test(PoS|PreparePoS|AssetChanges|GetTransactionStatus)'`，确认缺少质押交易构造。
- [x] 新增 `internal/infra/pospool/transaction.go`，限定[四个合约方法](design.md#交易预览)。核对钱包目标和票数，仅质押附带本金。按[解锁估算](design.md#预计解锁时间)测试实际间隔、历史时间缺失时标明粗估、合约期限缺失时停止。
- [x] 新增 `internal/service/pos_prepare.go`。重新读取所选池和账户，按[金额与费用](design.md#金额与网络费检查)计算上限。复用 `estimateFee`、`TransferBalanceCheck`、`WalletRequest`。测试余额刚好够整票、差 1 Drip、退一票重估、Gas 异常和最终余额改变。明确金额不自动减少。
- [x] 比对预览与解码值。解除只入队，提取受两项上限约束。领取不传金额，收益由 25 增至 26 CFX 时，以 `TransactionService.GetTransactionStatus` 核实 26。回滚无收付，Trace 缺失保留未知，网络费独立核对。
- [x] 复跑测试及 `go test -count=1 ./internal/service`。提交 `feat: 准备普通池四种钱包请求并验证预期收付`。

<details><summary>准备入口和最大质押首轮候选测试</summary>

```go
// internal/service，MCP 拒绝显式空值，只有领取收益时省略 amount。指定金额解析为 *big.Int。
// PoSPreparation 按设计返回操作、金额、限制、预计收付、余额检查、估费和钱包请求。
func (s *PoSService) PreparePoSPoolTransaction(ctx context.Context, chainID int, from, pool common.Address, action, amount string) (PoSPreparation, error)

// 已检查 unit 为正。初始候选还须通过整笔交易估费。
func initialStakeVotes(balance, unit *big.Int) *big.Int {
    if balance.Sign() <= 0 { return new(big.Int) }
    available := new(big.Int).Sub(balance, big.NewInt(1))
    return available.Quo(available, unit)
}

func TestPoSStakeBoundary(t *testing.T) {
    drip := func(n int64) *big.Int { return new(big.Int).Mul(big.NewInt(n), big.NewInt(1_000_000_000_000_000_000)) }
    for balance, want := range map[int64]int64{999: 0, 1000: 0, 2500: 2, 3000: 2} {
        got := initialStakeVotes(drip(balance), drip(1000))
        if got.Cmp(big.NewInt(want)) != 0 { t.Fatal(balance, got) }
    }
}
```

</details>

### 6. MCP 接入与兼容性

- [x] 新增 `cmd/defi-mcp/pos_mcp_test.go`，扩展 `mcp_test.go`、`transaction_mcp_test.go`。复用 `servicesMCPClient`、`schemaFromTool`、`callMCPTool` 和 `checkMCPError`，覆盖工具发现、只读标记、输出 Schema、两种结果一致性和错误脱敏。
- [x] 运行 `go test -count=1 ./cmd/defi-mcp ./internal/mcp`，确认尚不能发现三个新工具。
- [x] 新增 `internal/mcp/pos.go`，修改 `server.go` 和 `cmd/defi-mcp/main.go`，复用任务 4 的服务实例。保留现有测试入口，完整服务注册三个新工具，交易状态工具只注册一次。接入超时和取消。
- [x] 按[参数组合](design.md#统一交易准备)同时约束 Schema 和处理函数。拒绝错链、空地址、未知操作、额外 calldata、部分领取、领取时显式传 `null` 和空字符串。检查错误请求的模拟上游调用数为零，错误不含请求原文或钱包请求。
- [x] 复跑测试。按[文档规范](../../../AGENTS.md#文档规范)更新 `README.md` 功能表和余额来源说明，链接总览迁移说明，移除已完成的规划项。提交 `feat: 接入 PoS Pool 工具并更新资产总览说明`。

<details><summary>注册接口与领取收益参数测试</summary>

```go
// internal/mcp/pos.go
func registerPoSTools(server *mcp.Server, pools *service.PoSService)

// cmd/defi-mcp，新增完整入口，旧入口保留原签名。
func newHandlerWithPoS(assets *service.AssetService, transfers *service.TransferService,
    approvals *service.ApprovalService, swaps *service.SwapService,
    transactions *service.TransactionService, pools *service.PoSService) http.Handler

func TestPoSClaimRejectsAmount(t *testing.T) {
    pools := service.NewPoSService(nil, nil)
    session, ctx, closeSession := servicesMCPClient(t, newHandlerWithPoS(nil, nil, nil, nil, nil, pools))
    defer closeSession()
    for _, amount := range []any{nil, "", "1", "all"} {
        checkMCPError(t, ctx, session, "prepare_pos_pool_transaction", map[string]any{
            "chainId": 1030, "action": "claim_rewards", "amount": amount,
            "from": "0x1111111111111111111111111111111111111111",
            "pool": "0x3cbc6F7D406fe9701573FE6DdF28f4F17b5d46A3",
        }, "amount")
    }
}
```

</details>

### 7. 两网验收和 PR

- [x] 新增 `cmd/defi-mcp/pos_integration_test.go`，扩展 `transaction_integration_test.go`。使用 `integration` 构建标签，复用 `bothNetworks`、`readOnlyRPC` 和 `liveTool`。Core 读取独立校验 `1029` 及只读方法，禁止测试网访问主网。
- [x] 两网通过标准 MCP 客户端核对名单、个人仓位和总览，按相同区块独立查询余额及每池原始数据。使用公开地址验证估费和预览，只解码钱包请求。用历史交易核对执行状态、Trace、收据及 `gasFee`。
- [x] 对照 [CI](../../../.github/workflows/ci.yml) 运行下列命令。格式和差异检查应无输出，其余命令应成功。逐项核对集成测试跳过原因。

```sh
gofmt -l .
go mod tidy -diff
go vet -tags=integration ./...
go test -race -count=1 ./...
go build ./...
go test -tags=integration -count=1 -v ./...
git diff --check
```

- [x] 提交 `test: 补充 PoS Pool 和资产总览两网只读验收`。自审整个分支，从 `codex/007-pos-pool` 向 `main` 创建草稿 PR。
- [x] 在 [PR #16](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/16) 按[验收记录](../../standards/workflow.md#验收记录)逐项列出版本、环境、命令、区块或历史交易哈希、结果与证据。分开记录模拟、两网只读和未验证项。完成独立评审、修复、复验及 CI 后交用户评审。
- [ ] 用户批准 PR 和验收结果且满足[合并门禁](../../standards/workflow.md#合并门禁)后 squash 合并。保留 GitHub 默认标题末尾的真实 PR 编号，核对 `main` 上的提交标题和链接后按[分支流程](../../standards/workflow.md#分支生命周期)清理。

## 验收对照

下表沿用 [Spec 验收标准](spec.md#验收标准)的顺序。任务 6 通过 MCP 核对结果，任务 7 记录实测状态。缺少样本或节点能力时写明影响，不以模拟代替实网验证。

| 场景 | 任务 | 关键证据 |
|---|---|---|
| 白名单范围 | 1、2 | 两网按地址核对 5 池和 2 池，入口与凭证分别识别 |
| 收益率和服务费 | 2 | 读数变化、分成链路、来源缺失和独立降级 |
| 不支持的矿池 | 1、3、5 | 流动池、跨网、未收录地址返回不同原因 |
| 个人仓位 | 3、5 | 三阶段互斥，零本金仍可领取 0.5 CFX |
| 指定金额 | 5 | 三类本金操作解码一致，非法金额拒绝，保留分次提取 |
| 最大金额质押 | 5 | 四个余额样例和逐次估费对应的实际票数 |
| 最大金额解除质押 | 3、5 | 两类限制重叠时 5 票可解除 3 票，解锁时间依据 |
| 最大金额提取 | 3、5 | 已解锁 3 票、池能付 2 票时留存 1 票 |
| 全部领取收益 | 5 | 仅选定池，预览 25、实收 26，网络费独立 |
| 无法领取收益 | 5、6 | 零收益和指定部分金额均无钱包请求 |
| 操作准备 | 5、6 | 逐项解码，费用不足、估算失败及不足一票均无请求 |
| 结果核验 | 5、7 | 四种操作的收据和 Trace，解除无本金到账，失败无收付 |
| 总资产估值 | 4 | 500 与 5,525 CFX 分别对应钱包小计和合计 |
| 防止重复计入 | 3、4 | 模拟索引滞后、提取和领取前后对账、凭证只计一次 |
| 仓位不完整 | 3、4 | 整批超时、单池本金失败、收益异常均无部分总览 |
| 仓位为零 | 3、4 | 协议列表为空，钱包估值保留 |
| 仅价格缺失 | 4 | 数量保留，可估值项求和，整体标为 `incomplete` |
