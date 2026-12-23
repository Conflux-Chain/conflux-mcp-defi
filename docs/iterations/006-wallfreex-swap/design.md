# 006 · WallFreeX 接入及跨 DEX 比价设计

已确认 · [Spec](spec.md) · [技术架构](../../architecture.md) · [MCP 工具规范](../../standards/mcp-tool-spec.md)

## MCP 接口

沿用 [005 的两个兑换工具](../005-swappi-swap/design.md#mcp-接口)。`all` 只表示询价范围，每份可用于兑换的报价都属于一家具体平台。

| 工具 | 平台参数 | 行为 |
|---|---|---|
| `quote_swap` | `dex` 为 `swappi` 或 `wallfreex` | 只查指定平台。省略时沿用 005 的 Swappi 询价行为 |
| `quote_swap` | `dex` 为 `all` | 一次查询两家，按[比价规则](spec.md#询价与比价)返回结果 |
| `prepare_swap` | 必填 `quote.dex`，仅允许 `swappi` 或 `wallfreex` | 原样传回用户选中的一份 `quote`，只复核该平台的报价和授权 |

`prepare_swap` 只从 `quote.dex` 读取平台，不重复设置顶层 `dex`。MCP 输入 Schema 和 Service 均校验平台。缺失、空值、`all` 或未知平台在访问上游前返回参数错误。服务不会代选平台，即使比价时只有一家成功。

### 询价结果

`quote_swap` 成功时统一返回顶层 `chainId` 和非空 `quotes` 数组。每家成功的平台占一项。每项包含可回传的 `quote`，以及同级的 `routes`、`priceImpactPercent`、`quotedAt`、`blockNumber`、`blockHash` 和 `warnings`。

`routes` 按实际兑换方向列出各路径的代币序列、各路投入和到账量、价格影响。WallFreeX 还列出每跳的池地址和费率。同一平台的拆单路径归入一份报价，金额按最小单位精确求和。

| 询价场景 | `quotes` 长度 | 结果要求 |
|---|---|---|
| 指定一家且成功 | 1 | 只返回该平台的报价 |
| `all` 且两家成功 | 2 | 按预计收付排序，保留两家报价供 Agent 判断 |
| `all` 且仅一家成功 | 1 | 在顶层 `failures` 数组列出失败的 `dex` 和脱敏后的 `reason`，表明比价不完整 |
| 没有有效报价 | 无 | 返回 MCP 工具错误，逐家说明失败原因 |

Service 将 `quote.quotedAmount` 按最小单位整数排序，固定投入降序，固定产出升序。工具说明提醒 Agent 按金额判断优劣或持平。同价时数组顺序不表示偏好。仅部分成功时返回 `failures`，此时不能断言唯一报价最优。

### 报价回传与复核

原有 Swappi 询价参数仍有效。005 调用方从读取顶层 `quote` 改为读取 `quotes[i].quote`，选中后原样传给 `prepare_swap`。路径、拆单明细、区块号和区块哈希均留在展示信息中，无需回传。

`quote` 固定包含 `chainId`、`dex`、`tokenIn`、`tokenOut`、`quotedAmount` 和下表中的一个指定金额。金额均为最小单位的正整数十进制字符串。

| 方式 | 指定金额 | `quotedAmount` |
|---|---|---|
| 固定投入 | `amountIn`，支付的 `tokenIn` 数量 | 预计收到的 `tokenOut` 数量 |
| 固定产出 | `amountOut`，收到的 `tokenOut` 数量 | 预计支付的 `tokenIn` 数量 |

`prepare_swap` 校验顶层网络与 `quote.chainId` 一致。每次调用都按指定平台、资产和固定金额重新询价，独立核实路径并更新风险提示。回传的 `quotedAmount` 只用于比较。授权后重试也执行相同复核。

- 预计收付变化时返回 `quote_updated` 和一份新的 `quote`，本次不生成钱包请求。用户确认后直接回传新 `quote`。
- 预计收付不变时，按最新核实的路径和报价执行 [005 的余额、授权和交易保护检查](../005-swappi-swap/design.md#报价保护与授权)。仅 `ready` 返回钱包请求，预览展示本次实际采用的路径。

## 服务分工与依赖

- **MCP**　复用两种金额方式的参数校验。询价结果、准备兑换的输入及更新后的报价中，`quote` 共用同一份 Schema。
- **Service**　按网络和平台分发请求，统一处理比价、风险、复核、授权、余额及费用。Swappi 和 WallFreeX 分别计算报价并构造各自的合约调用。共用的区块读取和 Multicall3 编解码归入基础设施层。
- **上游服务**　[Routing API 地址](https://github.com/v3-Swampy/v3-interface/blob/2797df0b6d1704bac0a3b2afa4f22d23438c07b9/src/service/swap/bestTrade.ts#L114-L129)由服务端配置。可选 `DEFI_MCP_WALLFREEX_QUOTE_URL` 默认为 `https://cdnqxybj18.execute-api.ap-southeast-1.amazonaws.com/prod/quote`，遵循 [Go 配置管理](../../standards/go-configuration.md)。只发送网络、资产、固定金额及方向，不发送钱包地址。响应体上限 1 MiB，请求时限 6 秒，为链上核验和本地回退保留时间。

## WallFreeX 合约

地址来自 [WallFreeX 前端配置](https://github.com/v3-Swampy/v3-interface/blob/2797df0b6d1704bac0a3b2afa4f22d23438c07b9/src/contracts/index.tsx#L39-L43)。在下列区块只读核对了三份合约的部署代码，以及 Router 和 Quoter 的 `factory()`、`WETH9()` 返回值。两者均指向各自网络的 Factory 和 WCFX。

| 合约 | 主网 1030 · 区块 163006774 | 测试网 71 · 区块 271713373 |
|---|---|---|
| Factory | `0x50caddc77c6727bdd3c78b428c149bf110b4f595` | `0x3ca06df0da13841e03b6ee24d2ab62023de41b03` |
| Quoter | `0x8e52aa02245134becdf3e0405a40ae04e151ed5c` | `0xeb6b81abf107f25c765a71ca6ba0952be5d43fc4` |
| Router | `0x3b02e356d09e758e2711bc64cf33e48f3e1239b8` | `0xddae0b2317505630854014ad0f9637d989073597` |

按网络校验 RPC 的链 ID、合约部署及上述关联关系。核验失败只停用受影响网络的 WallFreeX。WCFX 和只读 Multicall3 沿用 [005 的对应网络配置](../005-swappi-swap/design.md#报价与选路)。

## WallFreeX 报价来源

1. 优先请求 [WallFreeX Routing API](https://github.com/v3-Swampy/routing-api/blob/5e252f5aeb30abcedac9753b2fd3fcfdbe51db18/lib/handlers/quote/quote.ts#L348-L485)，获取单路径或拆单的候选方案。固定投入按各路投入量核对分配，固定产出按各路产出量核对分配。
2. 核对结构化路径的网络、首尾资产、中间连接、费率、各路正整数分配量及总和。通过 Factory 的 `getPool` 核实池地址。同一条路径不得重复经过同一代币，避免中途再次支付 WCFX 时动用其他路径的 CFX。不同路径可以共享代币，但不得共享池，否则前一路成交会改变后一路的报价。任一条件不满足时转入单路径回退。调用数据只由服务端构造。
3. 触发 [Spec 中的回退条件](spec.md#wallfreex-拆单与回退)时，由 MCP 独立在链上询价，按全额选择单条路径。回退不再依赖 Routing API。

**核验依据**　测试网区块 `271713981` 的固定产出样例中，API 返回的结构化池地址与 Factory 一致，展示文本 `routeString` 中的地址却不同。两条路径分别兑换 0.65 和 0.35 个水龙头 USDT，逐路复核的 WCFX 支付量与 API 一致。展示文本不能作为池地址来源。

### 同一区块比价

比价时先获取 WallFreeX 候选方案。API 返回或超时后，由 Service 读取一次最新区块头。两家 DEX 并行询价，各自最多使用 15 秒，且预留至少五分之一的剩余时间做主链复核。两家及本次本地回退共用该区块哈希，沿用 [005 的主链校验](../005-swappi-swap/design.md#只读聚合与-rpc-成本)。仅一家成功时再次核实区块仍在主链，再返回该报价。单查 Swappi 时直接读取最新区块头。

- **路径有效**　保留候选路径和拆单比例，按各路分得的固定投入或固定产出调用链上 Quoter。各路收付、总额和价格影响以同一区块的链上结果为准。API 区块较早不会单独触发回退，但原分配比例在新区块可能已非最优。
- **方案不可用**　资产、池、路径或分配数量未通过核验，或无法核实全额成交时，按本地单路径策略重新询价。无法确认区块仍在主链上时，丢弃该区块的结果，不混用不同区块的报价。

**只读样例**　主网 10 WCFX 换 USDT，Routing API 返回区块 `163062535`，响应后 RPC 最新区块为 `163062541`。两个区块的 WallFreeX 链上报价均为 0.290307032991343123 USDT。测试网同一询价的 API 和 RPC 区块均为 `271778473`。

### 全额核验

[主网 Quoter](https://evmapi.confluxscan.org/api?module=contract&action=getsourcecode&address=0x8e52aa02245134becdf3e0405a40ae04e151ed5c) 和[测试网 Quoter](https://evmapi-testnet.confluxscan.org/api?module=contract&action=getsourcecode&address=0xeb6b81abf107f25c765a71ca6ba0952be5d43fc4) 在固定产出且价格限制参数为零时校验足额到账。固定投入只返回产出，需逐跳排除流动性耗尽导致的部分成交。

对该跳投入 `x`、产出 `y`，在同一池、同一区块用固定产出询价反查所需投入。仅接受以下两种结果，其余情况放弃该路径。

- 取得 `y` 恰好需要 `x`。
- 取得 `y` 需要的投入小于 `x`，但取得 `y + 1` 需要超过 `x` 的投入。该分支允许最小单位取整造成的差额。

### 本地回退的选路范围

本地回退沿用 [005 的中间代币候选集](../005-swappi-swap/design.md#中间代币与-pair-发现)，比较直兑、两跳和三跳的全额单路径报价。3 跳上限只适用于本地搜索。Routing API 提供的路径独立核验。

按代币对和[费率档位](https://github.com/v3-Swampy/v3-interface/blob/2797df0b6d1704bac0a3b2afa4f22d23438c07b9/src/service/pairs&pool/index.ts#L13-L17)查询 Factory，排除未建池的组合，再通过 Multicall3 分组调用 Quoter。主网区块 `163061784` 和测试网区块 `271777716` 已核实两网均启用 0.05%、0.3% 和 1% 三档费率。

单条路径无法成交时继续比较其余路径，按全额报价从优到劣依次核实。整批读取失败时报告上游错误。回退成功时在该平台的 `warnings` 中注明原因和单路径限制，仍可参与跨平台比价。

主网区块 `163061784` 的 WCFX 换 USDT 只读样例，按跳数列出各组最高 Quoter 报价，未扣网络费。候选数按实际建池的路径和费率组合统计。该样例仅比较选路范围，未逐跳反查全额成交。

| 跳数 | 候选数 | 成功报价数 | 投入 100 WCFX | 投入 10,000 WCFX |
|---|---|---|---|---|
| 1 | 2 | 1 | 0.672476 USDT | 0.868954 USDT |
| 2 | 2 | 1 | 2.897790 USDT | 196.441290 USDT |
| 3 | 3 | 2 | 2.893881 USDT | 196.507130 USDT |

### 价格影响

按 [005 的计算口径](../005-swappi-swap/design.md#价格影响)计入交易池手续费和取整损耗。各跳读取同一区块的 `slot0.sqrtPriceX96`，按兑换方向使用其平方与 `2^192` 的比值或倒数。逐跳相乘得到路径的兑换前汇率。用整数分子、分母计算，仅展示时舍入。

每条路径的理论到账量为该路预计投入乘以兑换前汇率。整笔价格影响为 `1 − 总预计到账量 / 总理论到账量`，单路同理。按 [Spec 的阈值](spec.md#价格影响)独立判断。拆单警告中的资金占比按该路预计投入占总预计投入的比例计算。固定产出时按各路指定产出和兑换前汇率反推理论投入，汇总后展示多付的数量。

## WallFreeX 兑换准备

### 路径与交易期限

参照 [WallFreeX 前端的交易构造](https://github.com/v3-Swampy/v3-interface/blob/2797df0b6d1704bac0a3b2afa4f22d23438c07b9/src/service/swap/handleSwap.ts#L34-L89)，在同一笔 Router `multicall` 中按路径调用 `exactInput` 或 `exactOutput`。固定投入按兑换方向编码代币与费率，固定产出反向编码。所有路径共用准备交易时最新区块时间加 30 分钟的到期时间，与 [WallFreeX 默认期限](https://github.com/v3-Swampy/v3-interface/blob/2797df0b6d1704bac0a3b2afa4f22d23438c07b9/src/service/settings/transactionDeadline.ts#L10-L18)的时长一致。

### 滑点保护

沿用 [005 的滑点规则](../005-swappi-swap/design.md#报价保护与授权)。`s` 为用户确认的 `slippageBps`，每条路径独立设限，金额均按最小单位进行整数运算。

| 方式 | 每条路径的合约限制 | 钱包预览 |
|---|---|---|
| 固定投入 | `amountOutMinimum` = ⌈该路预计到账 × (10000 − s) / 10000⌉ | 各路最低到账量之和 |
| 固定产出 | `amountInMaximum` = ⌊该路预计支付 × (10000 + s) / 10000⌋ | 各路最高支付量之和 |

固定投入时，[WallFreeX 前端](https://github.com/v3-Swampy/v3-interface/blob/2797df0b6d1704bac0a3b2afa4f22d23438c07b9/src/utils/slippage/index.ts#L3-L11)按预计到账量除以 `1 + 滑点比例` 计算下限，滑点大于零时更严格。MCP 对两家平台统一按到账量的最大允许降幅计算。

任一路径超出限额时整笔回滚，其他路径的价格改善无法抵消。逐路取整后的总限额最多比整笔取整严格 `路径数 − 1` 个最小单位。单路金额或合计超出 `uint256` 时停止准备。

### 授权与原生 CFX

总支付上限取固定投入量或各路最高支付量之和。支付 ERC-20 时据此核对余额以及对本网络所选 Router 的授权。额度不足时返回 `approval_required` 和授权参数，授权目标为总支付上限。

| 方向 | Router 调用与收付 |
|---|---|
| 支付 CFX | `value` 取总支付上限，另检查网络费。所有路径执行完后调用 `refundETH()`，未使用的 CFX 退回付款人 |
| 收取 CFX | 各路 WCFX 先进入 Router，最后调用 `unwrapWETH9`，按最低到账总量或固定产出量校验，解包后转给付款人 |
| 收取 ERC-20 | 各路直接以付款人为收款人。支付 ERC-20 时不附带 CFX |

以上支付逻辑参照 [主网 Router](https://evmapi.confluxscan.org/api?module=contract&action=getsourcecode&address=0x3b02e356d09e758e2711bc64cf33e48f3e1239b8) 和[测试网 Router](https://evmapi-testnet.confluxscan.org/api?module=contract&action=getsourcecode&address=0xddae0b2317505630854014ad0f9637d989073597) 的公开源码。对完整钱包请求估算网络费。交易执行后沿用 [005 的通用核验](../005-swappi-swap/spec.md#结果核验)，退款抵减支出。

## 验证边界

- **模拟测试**　通过 MCP 核对 Schema、结果一致性和失败分支。解码钱包请求，逐路对照预览，覆盖取整边界、全额核验、授权隔离、退款和解包。
- **两网只读验证**　用同一区块的合约调用复核两种金额方式和比价，区分 API 拆单与本地回退。以历史交易检验实际收付。没有可核实样本的场景单列，模拟结果不作为真实成交证据。
