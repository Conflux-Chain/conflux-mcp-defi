# 002 · 钱包余额及美元估值设计

已确认 · 2026-12-18 · [Spec](spec.md) · [技术架构](../../architecture.md) · [Go 配置管理](../../standards/go-configuration.md)

## 方案概览

在现有三层架构中扩展资产领域 Service，并新增两个基础设施适配器。

```text
MCP asset tools
        │
        ▼
AssetService
   ┌────┴────┐
   ▼         ▼
BalanceReader  PriceProvider
   │         │
   ▼         ▼
RPC         HTTP price source
```

- MCP 层只负责参数和结果映射。
- Service 层负责网络、地址、资产集合、金额计算、估值状态和错误分类。
- RPC 适配器负责指定区块的 CFX 和 ERC-20 余额读取。
- 价格适配器负责批量取得价格、来源和时间，不参与链上金额读取。

## 模块与接口

### `internal/service`

资产白名单和资产总览共用 `AssetService`。它依赖以下接口，便于单元测试和真实 RPC 验证。

`AssetService` 提供 `ListWhitelistedTokens` 和 `GetAssetOverview` 两个领域方法。白名单静态数据继续单独放在 `tokens.go`，方法和公共资产类型按资产领域归组。Service 文件按领域职责组织，MCP 工具数量不决定 Service 文件数量。

本轮完成后的相关目录保持按领域组织。

```text
internal/service/
  asset.go        AssetService、公共资产类型和构造函数
  tokens.go       两网白名单数据
  asset_test.go   资产领域测试
internal/mcp/
  asset.go        资产工具注册和处理函数
```

```go
type BalanceReader interface {
    ReadBalances(ctx context.Context, chainID int, address common.Address, tokens []Token) (BalanceSnapshot, error)
}

type PriceProvider interface {
    GetPrices(ctx context.Context, chainID int, assets []PriceAsset) (map[string]PriceQuote, error)
}
```

Service 按 `ListWhitelistedTokens` 获取对应网络的白名单，并在前面加入原生 CFX。它将原始余额与精度转成定点字符串，使用 `math/big.Int` 和 `math/big.Rat` 完成美元估值与求和。任何金额计算都不经过 `float32`、`float64` 或 JSON 浮点解码。

已确认金额计算使用 Go 标准库 `math/big`，不新增 `decimal.Decimal` 第三方依赖。美元结果使用 `big.Rat` 生成最多 18 位小数的定点文本，非负金额的中间值按半数远离零规则舍入，随后去除无意义的尾随零。

### `internal/infra/rpc`

新增按链 ID 选择的 RPC 读取器。

1. 使用 `eth_chainId` 校验配置端点确实对应请求网络。
2. 先读取一个最新区块号。
3. 使用同一个区块标签批量读取 `eth_getBalance` 和 ERC-20 `balanceOf(address)`。
4. 对返回值执行 ABI 解码和 `uint256` 范围校验。
5. 返回区块号和查询时间作为余额快照。

ERC-20 合约地址和精度只来自已确认白名单。合约调用失败、返回值无法解码或 RPC 超时均使本次工具调用失败，不返回部分余额。

### `internal/infra/price`

新增 HTTP 价格适配器，默认接入 DefiLlama current prices API。适配器维护白名单资产到上游资产标识的映射，批量请求并解析十进制价格、来源和时间。没有覆盖、价格过期、响应格式错误或上游暂时不可用时，将该资产标记为不可估值并保留余额。

已确认价格服务属于资产总览的外部依赖。价格不可用时保留链上余额，单项估值标记为不可用，总合计标记为不完整，不用猜测价格填充结果。

价格适配器使用独立的 HTTP 客户端和超时，不复用 MCP 请求的传输连接。它不把上游错误文本直接返回给客户端。

## MCP 工具

已确认新增 `get_asset_overview`。它与 `list_whitelisted_tokens` 一起由资产领域的注册函数完成注册，前者返回 CFX、白名单 ERC-20、美元估值和估值状态。

输入结构只有 `chainId int` 和 `address string`。注册时为 `chainId` 声明 `[1030, 71]` 枚举，为 `address` 声明字符串约束和说明。

已确认地址语义。本轮只接受带 `0x` 前缀的 20 字节 eSpace EVM 地址，拒绝 `cfx:` 等其他地址空间格式，不做地址转换，也不根据地址格式自动切换网络。通过校验后使用 `common.Address.Hex()` 输出校验和格式。

输出结构包含以下部分。

| 部分 | 设计 |
|---|---|
| 请求标识 | `chainId`、校验后 EVM 校验和地址 |
| 快照 | `blockNumber`、余额读取时间 |
| 资产 | `kind`、`address`、`name`、`symbol`、`decimals`、`rawBalance`、`balance`、`priceUsd`、`valueUsd`、`valuationStatus`、价格来源和时间 |
| 合计 | `totalUsd`、`valuationStatus` |

`rawBalance`、`balance`、`priceUsd`、`valueUsd` 和 `totalUsd` 使用 JSON 字符串。`rawBalance` 是最小单位非负整数文本。其余金额采用十进制定点文本，去除无意义的尾随零，零值表示为 `0`。美元金额计算使用有理数，输出最多 18 位小数，并在测试中固定舍入边界行为。

原生 CFX 使用固定的 `kind: native` 和 `address: native` 标识，ERC-20 使用合约地址。

## 配置

按 [Go 服务配置管理](../../standards/go-configuration.md) 增加以下可选配置，环境变量优先于 `.env`。

| 配置项 | 默认值 | 用途 |
|---|---|---|
| `DEFI_MCP_RPC_MAINNET_URL` | `https://evm.confluxrpc.com` | 主网只读 RPC |
| `DEFI_MCP_RPC_TESTNET_URL` | `https://evmtestnet.confluxrpc.com` | 测试网只读 RPC |
| `DEFI_MCP_PRICE_URL` | `https://coins.llama.fi/prices/current` | 价格服务基础地址 |

RPC 和价格请求均使用固定的服务端超时。启动时只校验 URL 格式，不在启动阶段强制访问上游。`.env.example` 只展示注释后的默认值，保持复制示例即可启动本地服务。

已确认配置方式。默认值使用上述官方地址，环境变量优先于工作目录下的 `.env`，`.env` 优先于程序默认值。服务启动时不探测上游可用性，实际查询时再执行 RPC 链 ID 校验和价格请求。

## 错误与降级

- MCP 参数错误沿用 SDK 校验，并由工具中间件统一为不泄露内部类型信息的提示。
- 地址格式错误在 Service 层拦截，不发起 RPC 或价格请求。
- RPC 链 ID 不匹配、余额读取失败、ABI 解码失败或超时返回 `isError: true`，不输出资产数据。
- 价格服务任何单次失败都只影响估值字段。余额结果仍返回，相关资产状态为 `unavailable`，合计状态为 `incomplete`。
- 工具错误文本只说明参数、网络或上游不可用，不包含 URL、响应正文、堆栈和请求凭据。

## 测试设计

- Service 单元测试使用内存 BalanceReader 和 PriceProvider，覆盖地址校验、网络隔离、零余额、重复符号、整数边界、定点乘法、舍入和部分不可估值。
- RPC 适配器测试使用 `httptest.Server` 检查固定区块标签、批量请求、ABI 解码、链 ID 不匹配和 RPC 错误。
- 价格适配器测试使用 `httptest.Server` 检查批量映射、十进制解析、过期价格、缺失价格和响应错误。
- MCP 测试通过 Streamable HTTP 检查工具发现、Schema、两网调用、结构化结果与文本结果一致，以及所有参数错误场景。
- 真实只读验证在两网各选一个专用地址，记录 RPC URL、区块高度、价格时间和未覆盖资产。验证只读调用，不进行签名、广播或资产操作。

## 风险与取舍

| 风险 | 应对 |
|---|---|
| 白名单资产较多，单次读取请求数增加 | 使用固定区块标签的 JSON-RPC 批量调用，保留超时和响应大小限制 |
| 价格源覆盖不足或短暂不可用 | 余额和估值状态分离，未知价格不猜测，逐项和总合计明确降级 |
| 上游返回浮点 JSON | 使用 `json.Number` 或原始文本解析为 `big.Rat`，禁止默认浮点解码 |
| RPC 端点配置错误 | 每次查询前校验 `eth_chainId`，不允许静默切换网络 |
| 地址或合约数据异常 | 严格校验 20 字节地址、`uint256` 解码和结果长度，失败即整次查询失败 |
