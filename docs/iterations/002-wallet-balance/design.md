# 002 · 钱包余额及 USDT 估值设计

已确认并实现 · 2026-12-21 · [Spec](spec.md) · [技术架构](../../architecture.md)

已确认资产总览改用 [ConfluxScan eSpace Open API](https://evmapi.confluxscan.org/doc)。本轮持仓和估值范围以修订后的 Spec 为准，统一使用 USDT 作为报价币种。

## 代码组织

`AssetService` 是 `service` 包中的 Go 结构体。白名单和资产总览共用一个服务，按资产领域组织文件。

| 文件 | 职责 |
|---|---|
| `internal/mcp/asset.go` | 注册 `list_whitelisted_tokens` 和 `get_asset_overview`，适配 MCP 请求和响应 |
| `internal/service/asset.go` | 定义 `AssetService`、公共资产类型和构造函数，提供 `ListWhitelistedTokens` 和 `GetAssetOverview` |
| `internal/service/tokens.go` | 维护两网白名单数据 |
| `internal/infra/scan/client.go` | 封装两个 Scan 接口，处理 HTTP、分页和响应解析 |

`ListWhitelistedTokens` 只读本地清单。`GetAssetOverview` 通过注入的客户端读取持仓，在服务内按 `chainId` 和合约地址匹配白名单并计算估值。Scan 客户端不依赖 `service` 或 MCP。

## 持仓查询

1. 校验[网络](../../architecture.md#网络选择)和地址。只接受 `0x` 加 40 位十六进制字符，拒绝 Core Space 地址，不转换地址空间。校验失败时不请求上游。
2. 调用 `GET /account/tokens`，传入 `account`、`skip` 和 `limit`，省略 `tokenType` 以兼容当前接口对 `native` 类型筛选的实际行为。按 `skip`、`limit` 分页，每页最多 100 项，在 Service 层保留 native 和 ERC20 并过滤 NFT。按资产标识去重，原生 CFX 单独识别。
3. 优先复用持仓中的代币信息。需要补充元数据时才调用 `GET /token/tokeninfos`，每批最多 30 个合约，按合约地址关联结果。该接口不提供账户余额。
4. 按 [Spec](spec.md#返回内容)筛选持仓并标记 `isWhitelisted`。Scan 提示部分代币可能缺失，返回索引来源、查询时间和覆盖提示，不推断统一的区块高度。

持仓请求超时、业务状态失败、余额无效或分页无法取完时，按 [MCP 规范](../../standards/mcp-tool-spec.md#错误处理)返回脱敏错误。Scan 成功但未返回 native 行时，补充一条零余额 CFX，以满足 CFX 始终展示的要求。不得用零余额填补 ERC-20 或其他缺失记录。

## 金额与估值

- 将 `amount` 按最小单位整数文本读入 `big.Int`。按 `decimals` 精确格式化可读余额，金额全程避免浮点解码和运算。
- 已确认 Scan 的 `priceInUSDT` 作为 USDT 报价。输出保留 `priceQuote`、`quoteCurrency: "USDT"`、`priceSource` 和 `priceUpdatedAt`。
- 用 `big.Rat` 计算 USDT 单价、单项估值和合计。先精确求和，输出时最多保留 18 位小数，半数远离零舍入，去掉小数末尾的零。
- 报价缺失、过期、非正值或缺少来源时保留余额，省略不可用的 USDT 数值，单项标记 `unavailable`，合计标记 `incomplete`。

## MCP 工具

`get_asset_overview` 声明只读，必填参数为 `chainId`（整数枚举 `1030`、`71`）和 `address`（字符串）。按 [MCP 工具规范](../../standards/mcp-tool-spec.md)返回结果。

| 部分 | 字段 |
|---|---|
| 查询 | `chainId`、`address`（通过 `common.Address.Hex()` 输出校验和格式）、余额来源、查询时间和覆盖提示 |
| 资产 | `kind`、`address`、`name`、`symbol`、`decimals`、`rawBalance`、`balance`、`quoteCurrency`、ERC-20 的 `isWhitelisted` |
| 估值 | `priceQuote`、`quoteCurrency`、`valueQuote`、`valuationStatus`、价格来源和时间 |
| 合计 | `totalQuote`、`quoteCurrency`、`valuationStatus` |

原生 CFX 的 `kind` 和 `address` 均为 `native`。ERC-20 使用合约地址。金额字段统一输出十进制字符串，零值为 `"0"`。`valueQuote` 和总合计字段的单位由 `quoteCurrency` 指定，本轮固定为 USDT。

## 配置

按 [Go 配置规范](../../standards/go-configuration.md)提供两网可选地址。启动时校验 URL 格式，查询时按网络选择端点，限制请求时间和响应大小，禁止跨网回退。

| 可选配置项 | 默认值 |
|---|---|
| `DEFI_MCP_SCAN_MAINNET_URL` | `https://evmapi.confluxscan.org` |
| `DEFI_MCP_SCAN_TESTNET_URL` | `https://evmapi-testnet.confluxscan.org` |
