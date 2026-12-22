# 005 · Swappi 兑换与通用交易结果核验设计

已确认 · [Spec](spec.md) · [架构](../../architecture.md) · [MCP 工具规范](../../standards/mcp-tool-spec.md)

## MCP 接口

| 只读工具 | 输入 | 结果 |
|---|---|---|
| 新增 `quote_swap` | `chainId`、`tokenIn`、`tokenOut` 和一个固定金额（`amountIn` 或 `amountOut`） | 报价 `quote`、价格影响、报价时间和风险提示 |
| 新增 `prepare_swap` | `chainId`、`from`、原样回传的 `quote`、必填的 `slippageBps` | 按[复核结果](#报价保护与授权)返回新报价、授权所需参数或钱包预览。仅准备完成时提供 `walletRequest` |
| 扩展 `get_transaction_status` | 沿用 `chainId`、`txHash` | 保留原字段，增加发起地址 `from`、实际网络费 `networkFee` 和资产净变化 `assetChanges` |

- **资产**　原生币写作 `CFX`，ERC-20 使用非零合约地址。询价和准备时均按网络和地址核对白名单，提示名单外资产及特殊代币风险。
- **金额**　`amountIn` 固定投入，按 `tokenIn` 的最小单位计量。`amountOut` 固定产出，按 `tokenOut` 的最小单位计量。只接受 `uint256` 范围内的十进制正整数文本。同时传入、均未传入或金额无效时，在访问 RPC 前返回参数错误。
- **报价**　`quote` 保留询价输入、`dex=swappi`、路径、区块号、区块哈希和 `quotedAmount`。固定投入时该金额为预计到账量，固定产出时为预计支付量，均按对应资产的最小单位返回。
- **滑点**　`slippageBps` 由用户确认，以整数基点传入，范围为 0 至 5000（含两端）。`50` 表示 0.5%，`0` 表示不接受任何不利价格变动。服务端不设默认值，不自动估算。缺失、`null`、类型错误或越界时，在访问 RPC 前返回参数错误。

## 报价与选路

按 [Swappi 部署配置](https://github.com/swappi-dex/swappi-interface/blob/f00ee64cbe0be2fe452d66984d20bf10d461b1cb/src/constants/addresses.ts) 固定合约。两网均使用 [Conflux 公布的 Multicall3](https://github.com/Conflux-Chain/conflux-documentation/blob/1d54192c95a8d86e15614d16d3810e5042a9afff/docs/espace/build/deployed-contracts.md) `0xeff0078910f638cd81996cc117bccd3edf2b072f`。启动时按链核验 RPC 网络、Multicall3 部署、Router 的 `factory()` 和 `WETH()`，后者应指向该网络的 WCFX。核验失败则停止该网络的兑换服务。

| 网络 | Router | Factory |
|---|---|---|
| 1030 | `0xe37b52296b0baa91412cd0cd97975b0805037b84` | `0xe2a6f7c0ce4d5d300f97aa7e125455f5cd3342f5` |
| 71 | `0x4f2c7ccd7b8d7a05bae594697b31e493d3be4535` | `0x36b83e0d41d1dd9c73a006f0c1cbc1f096e69e34` |

### 中间代币与 Pair 发现

沿用 [Swappi 的固定候选集方式](https://github.com/swappi-dex/swappi-interface/blob/e8f33004121e62fe6e8eae1fc2215823452f08aa/src/constants/routing.ts#L19-L28)。按[各网络的合约地址](../001-token-whitelist/whitelist.md)配置中间代币。输入和输出资产不受候选集限制。两者都在候选集外时，最多 3 跳的枚举上限如下。

| 网络 | 中间代币候选集 | 路径数上限 | 去重代币对数上限 |
|---|---|---|---|
| 主网（1030） | WCFX、WBTC、ETH、USDT、USDC、AxCNH、USDT0 | 50 | 36 |
| 测试网（71） | WCFX、BTC、ETH、USDT | 17 | 15 |

测试网的 BTC、ETH、USDT 使用水龙头合约。[Swappi 测试网配置](https://github.com/swappi-dex/swappi-interface/blob/e8f33004121e62fe6e8eae1fc2215823452f08aa/src/constants/addresses.ts#L99-L132)标作 USDT0 的合约在链上返回符号 FDEST，与项目收录的 USDT0 地址不同。

| 时机 | 处理方式 |
|---|---|
| 服务启动及每分钟刷新 | 各网络独立预热。将候选代币两两组合，查询 Factory 的 `getPair`。按网络、Factory 和排序后的两个合约地址缓存已部署的 Pair 地址 |
| 用户询价 | 对直兑、首尾资产与候选代币、候选代币之间的组合去重，在报价区块补查未命中的 Pair。零地址只表示该区块尚未建池，不跨区块缓存 |
| 刷新失败 | 保留已核实的地址，按需补查。询价时仍无法读全所需数据则返回上游错误，避免把读取失败当成无池 |
| 池地址失效 | 储备子调用返回异常时，本次询价失败。仅清除受影响的缓存项，下一次询价统一补查 |

### 只读聚合与 RPC 成本

JSON-RPC Batch 合并 HTTP 请求，按方法调用限流时仍计 N 次。使用 Multicall3 的 `aggregate3`，将同一阶段的合约读取合并为一次 `eth_call`。只聚合服务构造的 Factory `getPair` 或已核实的 Pair `getReserves`，不接受外部目标和调用数据。子调用失败或结果缺失、格式异常时整批报错，不自动拆成逐池请求。

每次询价先通过 `eth_getBlockByNumber` 取得最新区块头。后续 `eth_call` 均按 [EIP-1898](https://eips.ethereum.org/EIPS/eip-1898) 指定同一 `blockHash` 和 `requireCanonical: true`。节点不支持或区块已脱离主链时停止报价。

成功选路时，Pair 地址全部命中需 **3 次 RPC**（区块头、聚合读储备、Router 复核）。有未命中的代币对时，读储备前先聚合查池，共 **4 次 RPC**。每阶段按一次聚合计算，不含启动和后台刷新。聚合仍受节点计算量、Gas 和超时限制。

### 路径比较

1. **选路范围**　CFX 映射为 WCFX，拒绝映射后首尾相同的请求。排除首尾资产后，枚举直兑和经过 1 至 2 个不同中间代币的有序路径。剩余 `m` 个候选时最多有 `1 + m + m × (m − 1)` 条路径。
2. **读取池数据**　每个相关池只读一次储备量，所有路径共用。区分无连通路径和流动性不足。某跳投入后储备超过 Pair 的 `uint112` 上限时，该路径无法成交。
3. **比较报价**　每条路径独立按全额报价。按[池公式](https://github.com/swappi-dex/swappi-interface/blob/f00ee64cbe0be2fe452d66984d20bf10d461b1cb/src/uniswap-v2-sdk/entities/pair.ts)逐跳用 `big.Int` 计算，固定产出反向计算。按 Spec 选出一条路径，同价优先跳数少，再按地址序。
4. **合约复核**　用同区块 Router 的 `getAmountsOut` 或 `getAmountsIn` 逐跳核对选中路径。结果不符或区块哈希改变时放弃报价。

### 价格影响

按[整条路径的成交汇率](https://github.com/swappi-dex/swappi-interface/blob/e8f33004121e62fe6e8eae1fc2215823452f08aa/src/uniswap-router-sdk/entities/trade.ts#L149-L163)相对兑换前池内汇率的降幅计算，包含池手续费和逐跳取整损耗。两种报价方式都用同一区块、按兑换方向排列的储备量，不依赖法币估值。

设 `X`、`Y` 分别为各跳输入、输出储备的乘积，`I`、`O` 分别为本次报价的投入量、到账量。用 `big.Int` 判断 `100 × O × X < 85 × I × Y`，成立时价格影响超过 15%。仅展示时舍入，判断不受滑点影响。

**高价格影响警告**　先按预计收付选出最优路径，再按 [Swappi 的 15% 阈值](https://github.com/swappi-dex/swappi-interface/blob/e8f33004121e62fe6e8eae1fc2215823452f08aa/src/constants/misc.ts#L33-L40)判断是否警告。`quote_swap` 和 `prepare_swap` 均按本次报价在 `warnings` 中附加 `type: "high_price_impact"` 及可直接展示的说明。保留其他风险提示，不改变工具状态，不要求额外确认参数。

- **固定投入**　对照理论到账量 `I × Y / X` 与预计到账量 `O`，说明少收多少。钱包预览列出最低到账量。
- **固定产出**　对照理论投入量 `O × X / Y` 与预计投入量 `I`，说明多付多少。钱包预览列出最高支付量。

说明中列出资产、差额和整条路径的价格影响比例，注明比较基准为兑换前的池内汇率。差额已计入报价，滑点只限制后续不利变化。建议减小金额重新询价。固定产出时，多付金额占理论投入的比例与汇率降幅不同，分开表述。

## 报价保护与授权

**实时复核**　每次 `prepare_swap` 都校验网络、协议、资产和固定金额，按最新区块重新选路并计算价格影响。服务不保存报价，也无需读取历史状态。回传的区块号和哈希仅标明报价时点。交易路径和收付限制由服务按本次链上报价计算。无法取得有效报价时返回工具错误。

以下三种状态均为正常的结构化结果，按表中顺序判断。只有 `ready` 包含 `walletRequest`。

| 复核结果 | `status` | 返回内容 |
|---|---|---|
| 按最小单位比较的 `quotedAmount` 变化 | `quote_updated` | 新报价及最新风险提示。参照 [Swappi 确认窗口](https://github.com/swappi-dex/swappi-interface/blob/e8f33004121e62fe6e8eae1fc2215823452f08aa/src/components/swap/ConfirmSwapModal.tsx#L19-L79)，调用方须让用户重新确认后再回传 |
| 报价一致、支付余额充足，ERC-20 授权额度不足 | `approval_required` | 最新报价、风险提示、当前额度 `currentAllowance`、所需额度 `requiredAllowance` 和授权工具参数 `approvalArgs` |
| 复核一致且余额、授权、网络费检查通过 | `ready` | 预计收付、成交限制、路径、交易到期时间、检查结果、预估网络费、风险提示和按本次链上报价构造的 `walletRequest` |

**滑点提示**　沿用 [Swappi 手动设置](https://github.com/swappi-dex/swappi-interface/blob/e8f33004121e62fe6e8eae1fc2215823452f08aa/src/components/TransactionSettings/index.tsx#L109-L131)的提示阈值。低于 5 基点时提示交易容易失败，高于 100 基点时提示抢跑风险。两种提示均不阻止准备交易，也不调整滑点。

**滑点保护**　复核一致后才应用滑点（`s = slippageBps`），向保护用户的方向取整。结果超出 `uint256` 时拒绝。

| 方式 | 写入交易的限制 | 所需支付余额及 ERC-20 授权额度 |
|---|---|---|
| 固定投入 | 最低到账 = ⌈预计到账 × (10000 − s) / 10000⌉ | 固定投入量 |
| 固定产出 | 最高支付 = ⌊预计支付 × (10000 + s) / 10000⌋ | 最高支付量 |

**余额与授权**　先查支付资产余额，余额不足时提示差额。支付 CFX 跳过授权检查。支付 ERC-20 时复用 [004](../004-erc20-approvals/design.md) 实查额度，读取失败时返回工具错误。仅当 `currentAllowance < requiredAllowance` 时返回 `approval_required`。

用户确认后，调用方可将 `approvalArgs` 原样传给 `prepare_erc20_approval`。服务端按当前网络填写 `chainId`、`owner = from`、`token = tokenIn`、`spender = Swappi Router`、`amount = requiredAllowance`。额度均为最小单位的十进制整数文本。`amount` 是目标总额，已有部分授权时也填写全额。

授权交易执行后重新调用 `prepare_swap`，从询价开始复查余额、授权和费用。仅凭授权交易哈希不能判定额度已生效。

## 钱包请求

**交易期限**　参照 Swappi 的[默认期限](https://github.com/swappi-dex/swappi-interface/blob/e8f33004121e62fe6e8eae1fc2215823452f08aa/src/constants/misc.ts#L14-L18)和[计算方式](https://github.com/swappi-dex/swappi-interface/blob/e8f33004121e62fe6e8eae1fc2215823452f08aa/src/hooks/useTransactionDeadline.ts#L9-L17)，Router 的 `deadline` 默认为本次准备交易时的最新区块时间加 1800 秒。预览与合约参数共用这一时间戳。询价和等待授权不占用这 30 分钟。

按兑换方向和金额类型选择[标准方法](https://github.com/swappi-dex/swappi-interface/blob/f00ee64cbe0be2fe452d66984d20bf10d461b1cb/src/uniswap-v2-sdk/router.ts)，将复核后的整条路径编码为一个 `path`，只生成一笔 Router 调用。收款地址固定为 `from`，调用方不能传入收款地址、Router、授权对象或任意调用数据。

| 方向 | 固定投入 | 固定产出 | 钱包请求的 `value` |
|---|---|---|---|
| CFX → 代币 | `swapExactETHForTokens` | `swapETHForExactTokens` | 固定投入量或最高支付量 |
| 代币 → CFX | `swapExactTokensForETH` | `swapTokensForExactETH` | 省略 |
| 代币 → 代币 | `swapExactTokensForTokens` | `swapTokensForExactTokens` | 省略 |

对最终请求复用 [003](../003-transfers/design.md) 的网络费预留及钱包格式。预估 Gas 用量和单价必须为正。核对 CFX 余额可覆盖 `value` 和预留费用，返回前再次检查时效。余额不足、估算失败或超时均不输出交易请求。

## 单笔交易查询

### 通用网络费

从已有的 [eSpace 收据](https://github.com/Conflux-Chain/conflux-documentation/blob/1d54192c95a8d86e15614d16d3810e5042a9afff/docs/espace/build/jsonrpc-compatibility.md#extra-fields-of-transaction-receipts)读取 `gasFee`，以 Drip 为单位转成十进制整数字符串。费用缺失或无效时返回 `null`，仅在链上明确为零时返回 `"0"`。

[主网样本](https://evm.confluxscan.org/tx/0x21293426305bbcd6a4d89f9cc9f7888ea33af836d1dc4272d71121bc3bf1e546)的 `gasFee` 为 7,543,712,000,000,000 Drip，按 `gasUsed × effectiveGasPrice` 计算仅为 5,763,384,000,000,000 Drip，因此不以该乘积回填。

### 资产净变化

顶层 `from` 为交易发起地址，也是 `assetChanges` 的核算对象。对成功交易，按资产汇总该地址的收入减支出。自转相抵，退款抵减支出，忽略其他地址之间的转移。网络费只计入 `networkFee`。

| 每项字段 | 含义 |
|---|---|
| `kind`、`address` | 沿用[资产总览](../002-wallet-balance/design.md#mcp-工具)的资产标识。原生 CFX 两项均为 `native`，ERC-20 用 `ERC20` 和合约地址。按网络和资产标识合并 |
| `amount` | 最小单位的十进制整数字符串，正数为净收入，负数为净支出。净额未知时为 `null`，已核实为零时略去该项 |
| `reason` | 仅在净额未知时说明原因，例如 `trace_unavailable`。不返回原始 RPC 错误 |
| `symbol`、`decimals`、`name` | 可用时提供展示信息。缺失时保留已核实的原始金额，不按名称或符号合并资产 |

### 通用收付核验

先核对发起地址、交易哈希及区块哈希，避免混用不同交易或重组前后的数据。eSpace 系统交易可显式以零地址发起。此时不把 ERC-20 铸造或销毁算成零地址的收付。

| 来源 | 处理方式 |
|---|---|
| ERC-20 | 按收据中标准 `Transfer` 日志的发出合约归集。校验事件签名、两个索引地址和 32 字节金额，排除 ERC-721 同名事件。计入涉及发起地址的铸造、销毁和转账 |
| CFX 外层转移 | 计入交易的 `value`，与 `trace_transaction` 的根调用核对，根调用不重复入账。创建合约时根据收据确认目标 |
| CFX 内部转移 | 按调用树统计实际转移价值的调用、创建合约及自毁转账。排除失败或祖先回滚的分支，忽略 `DELEGATECALL`、`CALLCODE` 等调用本身携带的上下文金额 |

只覆盖标准 ERC-20 的事件语义。非标准代币可能漏报或伪造事件，元数据和事件本身均不能证明代币可信。区块间余额差可能混入同区块的其他交易，不用于推算单笔净额。

### 按交易状态返回结果

| 状态 | `from` 来源 | `networkFee` | `assetChanges` |
|---|---|---|---|
| `not_found` | 省略 | 省略 | 省略 |
| `pending` | `tx.from` | 省略 | 省略 |
| `failed` | `receipt.from` | 按收据返回 | 交易已回滚，返回 `[]` |
| `executed`，核验完整 | `receipt.from` | 按收据返回 | 列出各项净变化，确认无净变化时返回 `[]` |
| `executed`，Trace 不可用或不可信 | `receipt.from` | 按收据返回 | 保留已核实的 ERC-20 项，CFX 项返回 `amount: null` 和原因 |

**ERC-20 证据不足**　成功收据缺少 `logs` 或其值为 `null` 时，顶层返回 `erc20ChangesUnknownReason: "logs_unavailable"`。同一收据内的 `logIndex` 重复或格式无效时，受影响代币返回 `amount: null` 和 `reason: "invalid_log_index"`。未提供索引时逐条统计，不能仅按内容判重。

Trace 超时、限流、缺失或与交易矛盾时，保留原交易状态和确认信息。即使 `tx.value` 为零，也可能有内部 CFX 转入。此时不能用 `tx.value` 或空数组代替未知净额。

## 代码职责

- **MCP**　解析输入，按工具规范返回结果，保留脱敏的纠正提示。本轮三个工具的 RPC 操作各共用 25 秒时限，给 HTTP 响应留出时间。
- **Service**　`SwapService` 负责选路、限额和兑换准备。将状态查询从 `TransferService` 提取到 `TransactionService`，统一核算资产净变化和网络费。
- **基础设施**　沿用两网 RPC 配置，增加 Multicall3 只读聚合、收据日志和调用轨迹解码。Swappi 适配器负责协议合约地址、ABI、池计算及调用。
