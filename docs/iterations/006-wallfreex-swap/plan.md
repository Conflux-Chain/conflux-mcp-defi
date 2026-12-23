# 006 · WallFreeX 接入及跨 DEX 比价实施计划

已确认 · [Spec](spec.md) · [Design](design.md) · [迭代流程](../../standards/workflow.md)

> 执行时使用 `superpowers:executing-plans`，按任务勾选进度。若用户选择分派任务，改用 `superpowers:subagent-driven-development`。

**目标**　用一个 PR 扩展现有两个兑换工具，支持 WallFreeX 拆单、单路径回退、同区块比价和按用户选择准备兑换。

**架构**　基础设施层读取 Routing API、RPC 和合约。Service 核算报价、比较路径、复核收付和授权。MCP 负责接口校验与展示。

**技术栈**　Go 1.25+、go-ethereum、官方 MCP Go SDK、Streamable HTTP。

## 任务与依赖

| 顺序 | 交付物 | 依赖 | 主要验证 |
|---|---|---|---|
| 1 | 共享区块和 Multicall3 读取 | 005 | 固定主链区块、Swappi 回归 |
| 2 | WallFreeX 部署及路由候选 | 1 | 两网隔离、配置、超时、输入校验 |
| 3 | WallFreeX 链上复价与本地选路 | 2 | 拆单分配、全额成交、三档费率 |
| 4 | 用 Swappi 迁移报价结构 | 1 | 旧请求可用、精简报价可直接回传 |
| 5 | 双平台询价与价格影响 | 3、4 | 同区块、精确排序、部分失败、风险提示 |
| 6 | 按平台准备交易 | 5 | 逐路限额、授权、退款和解包 |
| 7 | 开放 MCP 平台选择 | 6 | 客户端发现、比价、选择和重试 |
| 8 | 两网验收与 PR | 7 | [13 项验收](#验收对照)、回归、独立评审 |

## 执行约束

- 遵守[安全红线](../../../AGENTS.md#安全红线)和[网络选择](../../architecture.md#网络选择)。只接受显式 `1030` 或 `71`，不接收私钥或助记词，不签名、不广播。
- 金额使用最小单位和 `big.Int`，比率使用整数分数。链上金额及合计校验 `uint256` 范围。外部路由只作候选，不接受外部交易数据。
- 任务 1–7 使用模拟上游。每项先运行所列测试，确认因目标行为缺失而失败，再实现并复跑至通过。仅提交该任务的代码、测试、文档和进度。
- 任务 8 通过实际 MCP 入口验收。设计调研样例只作测试输入。下文路径相对仓库根目录，同一段内的文件名沿用该段目录。

## 开发清单

### 1. 共享区块和 Multicall3 读取

- [x] 新增 `internal/infra/rpc/block_test.go`、`multicall_test.go`，修改 `internal/infra/swappi/client_test.go`、`pairs_test.go`。断言指定区块后不再读 latest，缺失区块字段、重组和损坏批次均失败。
- [x] 运行 `go test -race -count=1 ./internal/infra/rpc ./internal/infra/swappi`，确认缺少指定区块读取能力。
- [x] 新增 `internal/infra/rpc/block.go`、`multicall.go`。提取区块头读取、固定哈希的 `eth_call` 和 `aggregate3` 编解码。校验结果条数及重新编码后的字节，保留允许失败的单项状态。
- [x] 修改 `internal/infra/swappi/client.go`、`multicall.go`、`pairs.go`。保留 `Snapshot` 入口，转调 `SnapshotAt`。沿用 Pair 缓存、刷新与失效策略。测试独立解码聚合请求，不依赖移走的私有 ABI。
- [x] 复跑上述命令和 `go test -count=1 ./internal/service -run TestQuoteSwap`。确认 Swappi 调用次数不增加，损坏批次不拆成逐池 RPC。
- [x] 提交 `refactor: 共享指定区块的合约读取和 Multicall3 编解码`。

<details><summary>读取接口和指定区块测试</summary>

```go
// internal/infra/rpc，复用 client.go 的 Caller
type Block struct {
    Number, Timestamp uint64
    Hash common.Hash
}
type Call3 struct { Target common.Address; AllowFailure bool; CallData []byte }
type Result3 struct { Success bool; ReturnData []byte }
func LatestBlock(ctx context.Context, source Caller, chainID int) (Block, error)
func CallAt(ctx context.Context, source Caller, chainID int, hash common.Hash, target common.Address, data []byte) ([]byte, error)
func Aggregate3(ctx context.Context, source Caller, chainID int, hash common.Hash, contract common.Address, calls []Call3) ([]Result3, error)

// CallAt 的区块参数
func canonicalBlock(hash common.Hash) ethrpc.BlockNumberOrHash {
    return ethrpc.BlockNumberOrHashWithHash(hash, true)
}

// internal/infra/swappi
func (c *Client) SnapshotAt(ctx context.Context, chainID int, in, out common.Address, block infrarpc.Block) (Snapshot, error)

func TestSnapshotAtReusesBlock(t *testing.T) {
    r := &rpcFixture{block: 16}
    c := NewClient(r)
    if err := c.Refresh(t.Context(), 71); err != nil { t.Fatal(err) }
    r.requests = nil
    b := infrarpc.Block{Number: 16, Timestamp: 0x1234, Hash: common.HexToHash("0x11")}
    got, err := c.SnapshotAt(t.Context(), 71, testIn, testOut, b)
    if err != nil || got.BlockHash != b.Hash || slices.Contains(r.requests, "eth_getBlockByNumber") {
        t.Fatalf("block=%v calls=%v err=%v", got.BlockHash, r.requests, err)
    }
}
```

</details>

### 2. WallFreeX 部署及路由候选

- [x] 新增 `internal/infra/wallfreex/client_test.go`、`routing_test.go`，修改 `cmd/defi-mcp/config_test.go`。用模拟 RPC 和 `httptest.Server` 验证两网部署、请求字段、两种金额方式以及配置优先级。
- [x] 运行 `go test -count=1 ./internal/infra/wallfreex ./cmd/defi-mcp`，确认尚不能读取新配置和候选路径。
- [x] 按[配置规范](../../standards/go-configuration.md)修改 `cmd/defi-mcp/config.go` 和 `.env.example`。复用 `configValue`、`validateHTTPURL`，核对[默认地址](design.md#服务分工与依赖)、文件覆盖、环境覆盖、空值及非法 URL。
- [x] 新增 `internal/infra/wallfreex/client.go`。按[两网部署](design.md#wallfreex-合约)核实链 ID、合约代码、Factory 和 WCFX 关联。复用 005 的 WCFX、Multicall3 和中间代币配置，单网核验失败只影响该网 WallFreeX。
- [x] 新增 `internal/infra/wallfreex/routing.go`。限制响应字节数和子请求耗时，为链上读取留出时间。只发网络、资产、方向和金额。读取结构化 `route`，忽略 `routeString` 和外部 calldata。
- [x] 复跑测试。拒绝错链、首尾不符、断路、无效费率、重复池、零分配、溢出和总量不符。区分超时、429、异常响应、无路径和父上下文取消，错误不含 URL 或响应原文。
- [x] 提交 `feat: 按网络核实 WallFreeX 部署并读取路由候选`。

<details><summary>路由接口和配置测试</summary>

```go
// internal/infra/wallfreex
type Request struct {
    ChainID int
    In, Out common.Address
    Fixed *big.Int
    ExactIn bool
}
type Hop struct { In, Out, Pool common.Address; Fee uint32 }
type Allocation struct { Hops []Hop; Fixed *big.Int }
func NewClient(source infrarpc.Caller, httpClient *http.Client, quoteURL string) *Client
func (c *Client) Verify(ctx context.Context, chainID int) error
func (c *Client) Candidates(ctx context.Context, req Request) ([]Allocation, error)

// 逐路核对固定侧数量，累计时不改写输入
func matchesFixed(parts []Allocation, fixed *big.Int) bool {
    if fixed == nil || fixed.Sign() <= 0 || fixed.BitLen() > 256 { return false }
    sum := new(big.Int)
    for _, p := range parts {
        if p.Fixed == nil || p.Fixed.Sign() <= 0 || p.Fixed.BitLen() > 256 { return false }
        sum.Add(sum, p.Fixed)
    }
    return len(parts) > 0 && sum.BitLen() <= 256 && sum.Cmp(fixed) == 0
}

// cmd/defi-mcp/config_test.go
func TestWallFreeXConfig(t *testing.T) {
    t.Chdir(t.TempDir())
    const key = "DEFI_MCP_WALLFREEX_QUOTE_URL"
    if err := os.WriteFile(".env", []byte(key+"=https://file.example/quote"), 0600); err != nil { t.Fatal(err) }
    t.Setenv(key, "https://env.example/quote")
    cfg, err := loadConfig()
    if err != nil || cfg.WallFreeXQuoteURL != "https://env.example/quote" {
        t.Fatalf("url=%q err=%v", cfg.WallFreeXQuoteURL, err)
    }
}
```

</details>

### 3. WallFreeX 链上复价与本地选路

- [x] 新增 `internal/infra/wallfreex/pools_test.go`、`quoter_test.go` 和 `internal/service/swap_wallfreex_test.go`。模拟 API 拆单、正常单路径、候选失效和无全额路径。测试同池重复、API 超过三跳及全额反查边界。
- [x] 运行 `go test -count=1 ./internal/infra/wallfreex ./internal/service -run 'Test(WallFreeX|FullInput)'`，确认缺少同区块复价。
- [x] 新增 `internal/infra/wallfreex/pools.go`、`quoter.go`。用 Factory 核实每跳池地址，分阶段聚合 `getPool`、Quoter 和 `slot0`。校验返回长度及数值范围。固定产出倒推，固定投入按[全额核验](design.md#全额核验)逐跳反查。
- [x] 新增 `internal/service/swap_wallfreex.go`。候选按原分配重新计价，任一路不可核实则丢弃整份方案。沿用 `swap_quote.go` 的 `swapPaths`，按[回退范围](design.md#本地回退的选路范围)枚举 1–3 跳及 500、3000、10000 费率组合。去重池查询，排除未建池组合。
- [x] 回退按全额报价从优到劣核验，取第一条通过的路径。单项失败可继续，整批读取失败终止该次搜索。回退成功附原因和单路径风险，正常单路径不附回退警告。父请求取消立即停止。
- [x] 复跑测试，检查固定侧分配守恒、路径费用和方向一致、所有调用共用哈希。验证最高报价部分成交时选下一条，回退失败时不保留 API 金额。
- [x] 提交 `feat: 核验 WallFreeX 拆单并支持链上单路径回退`。

<details><summary>复价接口和逐跳反查测试</summary>

```go
// internal/infra/wallfreex，Route 按实际兑换方向保存，每跳一个池价
type Route struct {
    Hops []Hop
    AmountIn, AmountOut *big.Int
    SqrtPricesX96 []*big.Int
}
func (c *Client) Discover(ctx context.Context, chainID int, block infrarpc.Block, paths [][]common.Address) ([][]Hop, error)
func (c *Client) QuoteAt(ctx context.Context, req Request, block infrarpc.Block, parts []Allocation) ([]Route, error)
func (c *Client) QuotePaths(ctx context.Context, req Request, block infrarpc.Block, paths [][]Hop) ([]*big.Int, error)

// x 为本跳投入，atY 和 atNext 为反查 y 和 y+1 所需的投入。
// 只在 atY < x 且 y+1 未溢出时查询 atNext。缺失结果不能证明全额成交。
func fullInput(x, atY, atNext *big.Int) bool {
    if x == nil || x.Sign() <= 0 || atY == nil || atY.Sign() <= 0 { return false }
    return atY.Cmp(x) == 0 || (atY.Cmp(x) < 0 && atNext != nil && atNext.Cmp(x) > 0)
}

func TestFullInput(t *testing.T) {
    x, lo, hi := big.NewInt(100), big.NewInt(99), big.NewInt(101)
    if !fullInput(x, x, nil) || !fullInput(x, lo, hi) ||
        fullInput(x, lo, x) || fullInput(x, lo, nil) || fullInput(x, hi, nil) {
        t.Fatal("incorrect full-input verification")
    }
}
```

Service 的 `quoteWallFreeX(ctx context.Context, client *wallfreex.Client, req wallfreex.Request, block infrarpc.Block, parts []wallfreex.Allocation, candidateErr error) ([]wallfreex.Route, []SwapWarning, error)` 接收任务 2 的候选或失败原因。`QuotePaths` 返回每条候选路径的另一侧金额，单项失败为 `nil`。排序和最终选择在 Service，通过 `QuoteAt` 复核。

</details>

### 4. 用 Swappi 迁移报价结构

- [x] 修改 `internal/service/swap_quote_test.go`、`swap_prepare_test.go` 和 `cmd/defi-mcp/swap_mcp_test.go`。旧请求不传 `dex`，断言返回一个 Swappi 报价，只有六个字段需回传。两种金额方式都应能继续准备。
- [x] 运行 `go test -count=1 ./internal/service ./cmd/defi-mcp -run 'Test(QuoteSwap|PrepareSwap|Swap)'`，确认旧响应缺少 `quotes`。
- [x] 修改 `internal/service/swap_quote.go`、`swap_prepare.go`。把路径和区块信息移到[报价展示项](design.md#询价结果)，Swappi 使用 `SnapshotAt` 和 `VerifyQuote`。用 `SwapQuotes` 替换原询价结果，`SwapPreparation` 单列 `chainId` 并嵌入复核后的单份 `SwapOffer`。
- [x] 修改 `internal/mcp/swap.go`。在 `quotes.items.quote`、准备输入和准备输出共用同一份报价 Schema，限定正整数金额二选一，`quotes` 至少一项。此步先保留 Swappi 入口。
- [x] 同步修改 `cmd/defi-mcp/swap_integration_test.go` 的 `prepare`、`routerPath`、`checkRouter` 和预览断言。用展示项复核每次最新路径和区块，即使精简报价没有变化。
- [x] 复跑测试和 `go test -tags=integration -run '^### 5. 双平台询价与价格影响

- [ ] 扩展 `internal/service/swap_quote_test.go`、`swap_wallfreex_test.go`，新增 `swap_impact_test.go`。记录候选请求、读区块及两家合约的调用顺序。覆盖较旧 API 区块、超时回退、重组、同价、相差一个最小单位和单方或双方失败。
- [ ] 运行 `go test -race -count=1 ./internal/service -run 'Test(QuoteSwap|WallFreeX|SwapImpact)'`，确认缺少平台分发及拆单风险判断。
- [ ] 修改 `internal/service/swap_quote.go`。给 `SwapQuoteRequest` 增加 `DEX string`，给 `SwapService` 注入 WallFreeX 客户端。同步修改 `cmd/defi-mcp/main.go`、`swap_mcp_test.go`、`swap_integration_test.go` 和 Service 测试的构造调用。Swappi 独立用例允许 WallFreeX 客户端为空。
- [ ] 在 Service 校验网络、平台、资产和金额。涉及 WallFreeX 时先取候选或失败原因，再取一次 `LatestBlock`。两家询价和本地回退共用该哈希。旧 API 区块不改变分配，无法确认主链时丢弃受影响区块的全部结果。
- [ ] 按[比价规则](design.md#询价结果)保留有效结果。部分成功填入脱敏的 `failures`，全部失败按平台返回错误。单查不访问另一家，询价不查钱包。单路回退也参与排序，风险和网络费不改变顺序。
- [ ] 新增 `internal/service/swap_impact.go`。按[价格影响](design.md#价格影响)合并各路理论到账量，固定产出另算理论支付量。覆盖池方向颠倒、不同汇率和不同精度。严格超过 15% 才告警，拆单标注超限路径的投入占比和影响，单路径不重复告警。
- [ ] 复跑测试及 `go test -tags=integration -run '^$' ./...`。核对同名合约按地址区分、白名单外风险保留、两种金额方式下整笔和逐路阈值两侧均正确。
- [ ] 提交 `feat: 在同一区块比较两家报价并提示拆单风险`。

<details><summary>依赖注入、整数排序与阈值测试</summary>

```go
func NewSwapService(client *swappi.Client, wall *wallfreex.Client, source infrarpc.Caller) *SwapService

// 只对已核实为正 uint256 的金额排序。swapAmount 从十进制字符串读取 big.Int。
func sortOffers(offers []SwapOffer, exactIn bool) {
    slices.SortStableFunc(offers, func(a, b SwapOffer) int {
        cmp := swapAmount(a.Quote.QuotedAmount).Cmp(swapAmount(b.Quote.QuotedAmount))
        if exactIn { return -cmp }
        return cmp
    })
}

func TestQuoteSwapOneUnit(t *testing.T) {
    const a, b = "10000000000000000000", "9999999999999999999"
    offers := []SwapOffer{{Quote: SwapQuote{QuotedAmount: b}}, {Quote: SwapQuote{QuotedAmount: a}}}
    sortOffers(offers, true)
    if offers[0].Quote.QuotedAmount != a { t.Fatal(offers) }
    sortOffers(offers, false)
    if offers[0].Quote.QuotedAmount != b { t.Fatal(offers) }
}

// expected 是理论到账量，实际到账 actual 和 expected 均为正
func highImpact(actual *big.Int, expected *big.Rat) bool {
    left := new(big.Int).Mul(actual, expected.Denom())
    return left.Mul(left, big.NewInt(100)).Cmp(new(big.Int).Mul(expected.Num(), big.NewInt(85))) < 0
}

func TestSwapImpactBoundary(t *testing.T) {
    for amount, want := range map[int64]bool{849999: true, 850000: false, 850001: false} {
        if highImpact(big.NewInt(amount), big.NewRat(1000000, 1)) != want { t.Fatal(amount) }
    }
}
```

</details>

### 6. 按平台准备交易

- [ ] 新增 `internal/infra/wallfreex/router_test.go`，修改 `internal/service/swap_prepare_test.go`。覆盖两种金额方式、三种方向、两家授权隔离、选择较差报价、拆单变单路、报价好转或变差、授权后重试。
- [ ] 运行 `go test -count=1 ./internal/infra/wallfreex ./internal/service -run 'Test(Router|PrepareSwap|SwapLimit)'`，确认 WallFreeX 报价无法准备。
- [ ] 修改 `internal/service/swap_prepare.go`。在上游访问前校验网络和单一 `quote.dex`，仅复核该平台。预计收付变化返回 `quote_updated`，金额不变使用最新路径。复核和预览都更新白名单、回退、价格影响和滑点提示。
- [ ] 逐路调用 `swapLimit` 后核对合计。复用 `checkSwapToken`，用本网络所选 Router 和总支付上限检查余额与授权。额度不足返回 `approval_required`，重试从询价开始。
- [ ] 新增 `internal/infra/wallfreex/router.go`。按[合约调用规则](design.md#wallfreex-兑换准备)构造一个 `multicall`，解码逐项检查路径、费率、收款人、限额、区块时间加 1800 秒。支付 CFX 最后退款，收取 CFX 最后解包，支付 ERC-20 不附带 CFX。
- [ ] 用完整交易调用 `checkSwapFee`。测试余额刚好足够和差一单位、限额单路或合计溢出、期限溢出或已过期、费用估算失败和请求取消。只有 `ready` 有钱包请求。
- [ ] 复跑测试及 `go test -count=1 ./internal/service ./internal/infra/swappi`。确认预览和解码交易完全一致。提交 `feat: 按选定平台复核报价并准备 WallFreeX 兑换`。

<details><summary>准备接口与逐路取整测试</summary>

```go
// internal/infra/wallfreex，Hops 统一按展示方向传入，编码 exactOutput 时反转
type Leg struct { Hops []Hop; Fixed, Limit *big.Int }
type RouterSwap struct {
    Legs []Leg
    ExactIn, NativeIn, NativeOut bool
    Recipient common.Address
    Deadline uint64
}
func (s RouterSwap) Encode() ([]byte, error)

// internal/service
func (s *SwapService) PrepareSwap(ctx context.Context, chainID int, from common.Address, quote SwapQuote, slippageBps int) (SwapPreparation, error)

func swapLimits(amounts []*big.Int, bps int, exactIn bool) ([]*big.Int, *big.Int, error) {
    if len(amounts) == 0 { return nil, nil, errors.New("no swap routes") }
    sum := new(big.Int)
    limits := make([]*big.Int, len(amounts))
    for i, amount := range amounts {
        limit, err := swapLimit(amount, bps, exactIn)
        if err != nil { return nil, nil, err }
        limits[i] = limit
        if sum.Add(sum, limit).BitLen() > 256 { return nil, nil, errors.New("swap limit exceeds uint256") }
    }
    return limits, sum, nil
}

func TestSwapLimitsByRoute(t *testing.T) {
    for _, tc := range []struct{ exactIn bool; a, b, want int64 }{
        {true, 100, 100, 200},
        {false, 100, 100, 200},
        {false, 5170303217666856476, 2768955689132637462, 7978955201333491407},
    } {
        _, got, err := swapLimits([]*big.Int{big.NewInt(tc.a), big.NewInt(tc.b)}, 50, tc.exactIn)
        if err != nil || got.Cmp(big.NewInt(tc.want)) != 0 { t.Fatalf("got=%v err=%v", got, err) }
    }
}
```

前两例能识别先求和再取整的错误。末例采用测试网区块 `271713981` 的两路固定产出样本，仅作模拟回归。

</details>

### 7. 开放 MCP 平台选择

- [ ] 扩展 `cmd/defi-mcp/swap_mcp_test.go`，新增 `wallfreex_mcp_test.go`。用标准客户端和模拟上游检查工具列表、只读声明、Schema、文本 JSON 和结构化结果。
- [ ] 运行 `go test -count=1 ./cmd/defi-mcp -run 'Test(Swap|WallFreeX)'`，确认双平台请求尚未开放。
- [ ] 修改 `cmd/defi-mcp/main.go`，逐网核实部署，隔离失败并随进程取消。修改 `internal/mcp/swap.go`、`server.go`，开放[平台参数](design.md#mcp-接口)，同步工具说明、Schema 和脱敏错误。询价省略 `dex` 时只查 Swappi，显式空值报错。
- [ ] 覆盖错误网络、双金额、未知平台、准备时缺少 `quote.dex` 或传 `all`、重复顶层 `dex` 和注入路径或交易数据。确认均未访问上游。
- [ ] 串联比价、选择任一平台、准备、授权准备和再次复核。验证部分成功可继续、全部失败逐家说明。按[工具规范](../../standards/mcp-tool-spec.md)检查无 `bestDex`、`comparison` 或敏感上游信息。
- [ ] 复跑测试。更新 `README.md` 的 DEX 功能表，用一行说明旧请求和 `quotes[i].quote` 读取方式，链接[迁移说明](design.md#报价回传与复核)。提交 `feat: 开放 MCP 双平台询价和指定平台兑换准备`。

<details><summary>平台枚举和上游调用次数测试</summary>

```go
// internal/mcp/swap.go，询价输入增加 DEX string，JSON 标签为 dex,omitempty
func constrainDEX(quoteInput, returnedQuote *jsonschema.Schema) {
    quoteInput.Properties["dex"].Enum = []any{"swappi", "wallfreex", "all"}
    returnedQuote.Properties["dex"].Enum = []any{"swappi", "wallfreex"}
}

// cmd/defi-mcp/swap_mcp_test.go
func TestSwapRejectsAllBeforeRPC(t *testing.T) {
    r := newMCPSwapRPC(t)
    session, ctx, closeSession := r.connect(t)
    defer closeSession()
    q := swapQuoteArgs()
    q["dex"], q["quotedAmount"] = "all", "998"
    checkMCPError(t, ctx, session, "prepare_swap", map[string]any{
        "chainId": 1030, "from": swapOwner, "slippageBps": 0, "quote": q,
    }, "dex")
    if got := r.calls.Load(); got != 0 { t.Fatalf("unexpected RPC count %d", got) }
}
```

</details>

### 8. 两网验收与 PR

- [ ] 新增 `cmd/defi-mcp/wallfreex_integration_test.go`，扩展 `swap_integration_test.go`、`transaction_integration_test.go`。复用 `bothNetworks` 和 `readOnlyRPC` 限定只读方法。用 `liveTool[service.SwapQuotes]` 及 `liveTool[service.SwapPreparation]` 经 Streamable HTTP 验证。
- [ ] 两网各测两家 DEX × 两种金额方式 × 三种兑换方向，再测 `all`。独立读取同一哈希的 Swappi Router、WallFreeX Factory、Quoter 和池价。核实部署、分配及收付，记录平台、网络、区块、路径、金额和命令。
- [ ] 分开记录真实 Routing API、模拟 API 故障配真实 RPC、纯模拟三类证据。使用公开账户只读检查余额、授权、费用和钱包请求。用历史交易核验实际收付，记录交易哈希。无样本、节点不支持或测试跳过时标明未验证范围与影响。
- [ ] 执行下列检查。格式和差异检查应无输出，其余命令应成功。逐项核对集成测试日志中的跳过记录。

```sh
gofmt -l .
go mod tidy -diff
go vet -tags=integration ./...
go test -race -count=1 ./...
go build ./...
go test -tags=integration -count=1 -v ./...
git diff --check
```

- [ ] 提交 `test: 补充两网 WallFreeX 兑换和跨平台比价只读验收`。对照 Spec、架构和安全约束自审整个分支，从 `codex/006-wallfreex-swap` 向 `main` 创建一个草稿 PR。
- [ ] 在 PR 附版本、环境和[验收记录](../../standards/workflow.md#验收记录)。每项分别标明通过、失败或未验证和对应证据。取得独立评审结论，修复并复验，核对 CI 后交用户评审。
- [ ] 用户批准 PR 和验收结果，且[合并门禁](../../standards/workflow.md#合并门禁)全部满足后再 squash 合并。保留标题末尾的实际 PR 编号，核对 `main` 提交标题，按[分支流程](../../standards/workflow.md#分支生命周期)清理。

## 验收对照

下表按 [Spec 验收标准](spec.md#验收标准)原顺序列出取证方法，实际结果记入 PR。

| 场景 | 任务 | 关键证据 |
|---|---|---|
| 两网指定平台 | 1、4、7、8 | 旧请求、两网 24 组指定平台调用与同区块复价 |
| 白名单外代币 | 5、7 | 同名不同地址，单查、比价、准备的风险提示 |
| WallFreeX 拆单 | 2、3、6、8 | 逐路核价、固定侧求和、解码合约限额与预览对照 |
| 单路径回退 | 2、3、8 | 超时、限流、异常、无路径、核验失败、正常单路与无法全额成交 |
| 回退后复核 | 6、7 | 拆单变单路且金额变化，只返回更新报价和风险 |
| 价格影响边界 | 5、6 | 两种金额方式、整笔和单路恰好 15% 及上下相邻值 |
| 拆单风险 | 5、6、7 | 仅部分路径超限、同时超限、投入占比、排序与可继续准备 |
| 两家均能报价 | 5、7、8 | 同区块、同价、相差一个最小单位及回退后比价 |
| 仅一家能报价 | 5、7 | 双向故障注入、失败原因、选择剩余平台继续准备 |
| 两家均无法报价 | 5、7 | 工具错误分别说明两家原因，无报价或钱包请求 |
| 用户选择另一家 | 6、7 | 仅复核选择的平台，授权对象和交易目标保持一致 |
| 授权与复核 | 6、7、8 | 交叉授权不足、重试后变价、余额及费用检查失败 |
| 原生 CFX | 6、8 | 解码退款与解包，历史交易收据、日志和 Trace 核实净额与网络费 | ./...`。确认原 005 行为通过，集成套件能编译。提交 `refactor: 统一兑换报价列表并精简回传字段`。

<details><summary>返回类型和省略平台的 MCP 回归</summary>

```go
// internal/service，SwapQuote 删除 Path、BlockNumber、BlockHash
type SwapRoute struct {
    Path []string `json:"path"`
    Pools []string `json:"pools,omitempty"`
    Fees []uint32 `json:"fees,omitempty"`
    AmountIn string `json:"amountIn"`
    AmountOut string `json:"amountOut"`
    PriceImpactPercent string `json:"priceImpactPercent"`
}
type SwapOffer struct {
    Quote SwapQuote `json:"quote"`
    Routes []SwapRoute `json:"routes"`
    PriceImpactPercent string `json:"priceImpactPercent"`
    QuotedAt uint64 `json:"quotedAt"`
    BlockNumber string `json:"blockNumber"`
    BlockHash string `json:"blockHash"`
    Warnings []SwapWarning `json:"warnings"`
}
type SwapFailure struct {
    DEX string `json:"dex"`
    Reason string `json:"reason"`
}
type SwapQuotes struct {
    ChainID int `json:"chainId"`
    Quotes []SwapOffer `json:"quotes"`
    Failures []SwapFailure `json:"failures,omitempty"`
}
func (s *SwapService) QuoteSwap(ctx context.Context, req SwapQuoteRequest) (SwapQuotes, error)

// cmd/defi-mcp/swap_mcp_test.go
func TestSwapDefaultQuote(t *testing.T) {
    session, ctx, closeSession := swapMCPClient(t)
    defer closeSession()
    result := callMCPTool(t, ctx, session, "quote_swap", swapQuoteArgs())
    offers, ok := result["quotes"].([]any)
    if !ok || len(offers) != 1 || result["quote"] != nil { t.Fatal(result) }
    q := offers[0].(map[string]any)["quote"].(map[string]any)
    if len(q) != 6 || q["dex"] != "swappi" || q["quotedAmount"] != "998" { t.Fatal(q) }
    p := callMCPTool(t, ctx, session, "prepare_swap", map[string]any{
        "chainId": 1030, "quote": q, "from": swapOwner, "slippageBps": 50,
    })
    if p["status"] != "approval_required" || p["walletRequest"] != nil { t.Fatal(p) }
}
```

</details>

### 5. 双平台询价与价格影响

- [ ] 扩展 `internal/service/swap_quote_test.go`、`swap_wallfreex_test.go`，新增 `swap_impact_test.go`。记录候选请求、读区块及两家合约的调用顺序。覆盖较旧 API 区块、超时回退、重组、同价、相差一个最小单位和单方或双方失败。
- [ ] 运行 `go test -race -count=1 ./internal/service -run 'Test(QuoteSwap|WallFreeX|SwapImpact)'`，确认缺少平台分发及拆单风险判断。
- [ ] 修改 `internal/service/swap_quote.go`。给 `SwapQuoteRequest` 增加 `DEX string`，给 `SwapService` 注入 WallFreeX 客户端。同步修改 `cmd/defi-mcp/main.go`、`swap_mcp_test.go`、`swap_integration_test.go` 和 Service 测试的构造调用。Swappi 独立用例允许 WallFreeX 客户端为空。
- [ ] 在 Service 校验网络、平台、资产和金额。涉及 WallFreeX 时先取候选或失败原因，再取一次 `LatestBlock`。两家询价和本地回退共用该哈希。旧 API 区块不改变分配，无法确认主链时丢弃受影响区块的全部结果。
- [ ] 按[比价规则](design.md#询价结果)保留有效结果。部分成功填入脱敏的 `failures`，全部失败按平台返回错误。单查不访问另一家，询价不查钱包。单路回退也参与排序，风险和网络费不改变顺序。
- [ ] 新增 `internal/service/swap_impact.go`。按[价格影响](design.md#价格影响)合并各路理论到账量，固定产出另算理论支付量。覆盖池方向颠倒、不同汇率和不同精度。严格超过 15% 才告警，拆单标注超限路径的投入占比和影响，单路径不重复告警。
- [ ] 复跑测试及 `go test -tags=integration -run '^$' ./...`。核对同名合约按地址区分、白名单外风险保留、两种金额方式下整笔和逐路阈值两侧均正确。
- [ ] 提交 `feat: 在同一区块比较两家报价并提示拆单风险`。

<details><summary>依赖注入、整数排序与阈值测试</summary>

```go
func NewSwapService(client *swappi.Client, wall *wallfreex.Client, source infrarpc.Caller) *SwapService

// 只对已核实为正 uint256 的金额排序。swapAmount 从十进制字符串读取 big.Int。
func sortOffers(offers []SwapOffer, exactIn bool) {
    slices.SortStableFunc(offers, func(a, b SwapOffer) int {
        cmp := swapAmount(a.Quote.QuotedAmount).Cmp(swapAmount(b.Quote.QuotedAmount))
        if exactIn { return -cmp }
        return cmp
    })
}

func TestQuoteSwapOneUnit(t *testing.T) {
    const a, b = "10000000000000000000", "9999999999999999999"
    offers := []SwapOffer{{Quote: SwapQuote{QuotedAmount: b}}, {Quote: SwapQuote{QuotedAmount: a}}}
    sortOffers(offers, true)
    if offers[0].Quote.QuotedAmount != a { t.Fatal(offers) }
    sortOffers(offers, false)
    if offers[0].Quote.QuotedAmount != b { t.Fatal(offers) }
}

// expected 是理论到账量，实际到账 actual 和 expected 均为正
func highImpact(actual *big.Int, expected *big.Rat) bool {
    left := new(big.Int).Mul(actual, expected.Denom())
    return left.Mul(left, big.NewInt(100)).Cmp(new(big.Int).Mul(expected.Num(), big.NewInt(85))) < 0
}

func TestSwapImpactBoundary(t *testing.T) {
    for amount, want := range map[int64]bool{849999: true, 850000: false, 850001: false} {
        if highImpact(big.NewInt(amount), big.NewRat(1000000, 1)) != want { t.Fatal(amount) }
    }
}
```

</details>

### 6. 按平台准备交易

- [ ] 新增 `internal/infra/wallfreex/router_test.go`，修改 `internal/service/swap_prepare_test.go`。覆盖两种金额方式、三种方向、两家授权隔离、选择较差报价、拆单变单路、报价好转或变差、授权后重试。
- [ ] 运行 `go test -count=1 ./internal/infra/wallfreex ./internal/service -run 'Test(Router|PrepareSwap|SwapLimit)'`，确认 WallFreeX 报价无法准备。
- [ ] 修改 `internal/service/swap_prepare.go`。在上游访问前校验网络和单一 `quote.dex`，仅复核该平台。预计收付变化返回 `quote_updated`，金额不变使用最新路径。复核和预览都更新白名单、回退、价格影响和滑点提示。
- [ ] 逐路调用 `swapLimit` 后核对合计。复用 `checkSwapToken`，用本网络所选 Router 和总支付上限检查余额与授权。额度不足返回 `approval_required`，重试从询价开始。
- [ ] 新增 `internal/infra/wallfreex/router.go`。按[合约调用规则](design.md#wallfreex-兑换准备)构造一个 `multicall`，解码逐项检查路径、费率、收款人、限额、区块时间加 1800 秒。支付 CFX 最后退款，收取 CFX 最后解包，支付 ERC-20 不附带 CFX。
- [ ] 用完整交易调用 `checkSwapFee`。测试余额刚好足够和差一单位、限额单路或合计溢出、期限溢出或已过期、费用估算失败和请求取消。只有 `ready` 有钱包请求。
- [ ] 复跑测试及 `go test -count=1 ./internal/service ./internal/infra/swappi`。确认预览和解码交易完全一致。提交 `feat: 按选定平台复核报价并准备 WallFreeX 兑换`。

<details><summary>准备接口与逐路取整测试</summary>

```go
// internal/infra/wallfreex，Hops 统一按展示方向传入，编码 exactOutput 时反转
type Leg struct { Hops []Hop; Fixed, Limit *big.Int }
type RouterSwap struct {
    Legs []Leg
    ExactIn, NativeIn, NativeOut bool
    Recipient common.Address
    Deadline uint64
}
func (s RouterSwap) Encode() ([]byte, error)

// internal/service
func (s *SwapService) PrepareSwap(ctx context.Context, chainID int, from common.Address, quote SwapQuote, slippageBps int) (SwapPreparation, error)

func swapLimits(amounts []*big.Int, bps int, exactIn bool) ([]*big.Int, *big.Int, error) {
    if len(amounts) == 0 { return nil, nil, errors.New("no swap routes") }
    sum := new(big.Int)
    limits := make([]*big.Int, len(amounts))
    for i, amount := range amounts {
        limit, err := swapLimit(amount, bps, exactIn)
        if err != nil { return nil, nil, err }
        limits[i] = limit
        if sum.Add(sum, limit).BitLen() > 256 { return nil, nil, errors.New("swap limit exceeds uint256") }
    }
    return limits, sum, nil
}

func TestSwapLimitsByRoute(t *testing.T) {
    for _, tc := range []struct{ exactIn bool; a, b, want int64 }{
        {true, 100, 100, 200},
        {false, 100, 100, 200},
        {false, 5170303217666856476, 2768955689132637462, 7978955201333491407},
    } {
        _, got, err := swapLimits([]*big.Int{big.NewInt(tc.a), big.NewInt(tc.b)}, 50, tc.exactIn)
        if err != nil || got.Cmp(big.NewInt(tc.want)) != 0 { t.Fatalf("got=%v err=%v", got, err) }
    }
}
```

前两例能识别先求和再取整的错误。末例采用测试网区块 `271713981` 的两路固定产出样本，仅作模拟回归。

</details>

### 7. 开放 MCP 平台选择

- [ ] 扩展 `cmd/defi-mcp/swap_mcp_test.go`，新增 `wallfreex_mcp_test.go`。用标准客户端和模拟上游检查工具列表、只读声明、Schema、文本 JSON 和结构化结果。
- [ ] 运行 `go test -count=1 ./cmd/defi-mcp -run 'Test(Swap|WallFreeX)'`，确认双平台请求尚未开放。
- [ ] 修改 `cmd/defi-mcp/main.go`，逐网核实部署，隔离失败并随进程取消。修改 `internal/mcp/swap.go`、`server.go`，开放[平台参数](design.md#mcp-接口)，同步工具说明、Schema 和脱敏错误。询价省略 `dex` 时只查 Swappi，显式空值报错。
- [ ] 覆盖错误网络、双金额、未知平台、准备时缺少 `quote.dex` 或传 `all`、重复顶层 `dex` 和注入路径或交易数据。确认均未访问上游。
- [ ] 串联比价、选择任一平台、准备、授权准备和再次复核。验证部分成功可继续、全部失败逐家说明。按[工具规范](../../standards/mcp-tool-spec.md)检查无 `bestDex`、`comparison` 或敏感上游信息。
- [ ] 复跑测试。更新 `README.md` 的 DEX 功能表，用一行说明旧请求和 `quotes[i].quote` 读取方式，链接[迁移说明](design.md#报价回传与复核)。提交 `feat: 开放 MCP 双平台询价和指定平台兑换准备`。

<details><summary>平台枚举和上游调用次数测试</summary>

```go
// internal/mcp/swap.go，询价输入增加 DEX string，JSON 标签为 dex,omitempty
func constrainDEX(quoteInput, returnedQuote *jsonschema.Schema) {
    quoteInput.Properties["dex"].Enum = []any{"swappi", "wallfreex", "all"}
    returnedQuote.Properties["dex"].Enum = []any{"swappi", "wallfreex"}
}

// cmd/defi-mcp/swap_mcp_test.go
func TestSwapRejectsAllBeforeRPC(t *testing.T) {
    r := newMCPSwapRPC(t)
    session, ctx, closeSession := r.connect(t)
    defer closeSession()
    q := swapQuoteArgs()
    q["dex"], q["quotedAmount"] = "all", "998"
    checkMCPError(t, ctx, session, "prepare_swap", map[string]any{
        "chainId": 1030, "from": swapOwner, "slippageBps": 0, "quote": q,
    }, "dex")
    if got := r.calls.Load(); got != 0 { t.Fatalf("unexpected RPC count %d", got) }
}
```

</details>

### 8. 两网验收与 PR

- [ ] 新增 `cmd/defi-mcp/wallfreex_integration_test.go`，扩展 `swap_integration_test.go`、`transaction_integration_test.go`。复用 `bothNetworks` 和 `readOnlyRPC` 限定只读方法。用 `liveTool[service.SwapQuotes]` 及 `liveTool[service.SwapPreparation]` 经 Streamable HTTP 验证。
- [ ] 两网各测两家 DEX × 两种金额方式 × 三种兑换方向，再测 `all`。独立读取同一哈希的 Swappi Router、WallFreeX Factory、Quoter 和池价。核实部署、分配及收付，记录平台、网络、区块、路径、金额和命令。
- [ ] 分开记录真实 Routing API、模拟 API 故障配真实 RPC、纯模拟三类证据。使用公开账户只读检查余额、授权、费用和钱包请求。用历史交易核验实际收付，记录交易哈希。无样本、节点不支持或测试跳过时标明未验证范围与影响。
- [ ] 执行下列检查。格式和差异检查应无输出，其余命令应成功。逐项核对集成测试日志中的跳过记录。

```sh
gofmt -l .
go mod tidy -diff
go vet -tags=integration ./...
go test -race -count=1 ./...
go build ./...
go test -tags=integration -count=1 -v ./...
git diff --check
```

- [ ] 提交 `test: 补充两网 WallFreeX 兑换和跨平台比价只读验收`。对照 Spec、架构和安全约束自审整个分支，从 `codex/006-wallfreex-swap` 向 `main` 创建一个草稿 PR。
- [ ] 在 PR 附版本、环境和[验收记录](../../standards/workflow.md#验收记录)。每项分别标明通过、失败或未验证和对应证据。取得独立评审结论，修复并复验，核对 CI 后交用户评审。
- [ ] 用户批准 PR 和验收结果，且[合并门禁](../../standards/workflow.md#合并门禁)全部满足后再 squash 合并。保留标题末尾的实际 PR 编号，核对 `main` 提交标题，按[分支流程](../../standards/workflow.md#分支生命周期)清理。

## 验收对照

下表按 [Spec 验收标准](spec.md#验收标准)原顺序列出取证方法，实际结果记入 PR。

| 场景 | 任务 | 关键证据 |
|---|---|---|
| 两网指定平台 | 1、4、7、8 | 旧请求、两网 24 组指定平台调用与同区块复价 |
| 白名单外代币 | 5、7 | 同名不同地址，单查、比价、准备的风险提示 |
| WallFreeX 拆单 | 2、3、6、8 | 逐路核价、固定侧求和、解码合约限额与预览对照 |
| 单路径回退 | 2、3、8 | 超时、限流、异常、无路径、核验失败、正常单路与无法全额成交 |
| 回退后复核 | 6、7 | 拆单变单路且金额变化，只返回更新报价和风险 |
| 价格影响边界 | 5、6 | 两种金额方式、整笔和单路恰好 15% 及上下相邻值 |
| 拆单风险 | 5、6、7 | 仅部分路径超限、同时超限、投入占比、排序与可继续准备 |
| 两家均能报价 | 5、7、8 | 同区块、同价、相差一个最小单位及回退后比价 |
| 仅一家能报价 | 5、7 | 双向故障注入、失败原因、选择剩余平台继续准备 |
| 两家均无法报价 | 5、7 | 工具错误分别说明两家原因，无报价或钱包请求 |
| 用户选择另一家 | 6、7 | 仅复核选择的平台，授权对象和交易目标保持一致 |
| 授权与复核 | 6、7、8 | 交叉授权不足、重试后变价、余额及费用检查失败 |
| 原生 CFX | 6、8 | 解码退款与解包，历史交易收据、日志和 Trace 核实净额与网络费 |
