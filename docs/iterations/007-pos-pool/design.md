# 007 · PoS Pool 与资产总览设计

已确认 · [Spec](spec.md) · [技术架构](../../architecture.md) · [MCP 工具规范](../../standards/mcp-tool-spec.md)

## MCP 工具

三个工具遵循[网络选择规则](../../architecture.md#网络选择)，只读且在结果顶层返回 `chainId`。资产汇总扩展 `get_asset_overview`，交易结果沿用 `get_transaction_status`。

| 新增工具 | 输入 | 职责 |
|---|---|---|
| `list_pos_pools` | `chainId` | 查询矿池、收益率和服务费，无需钱包地址 |
| `get_pos_pool_positions` | `chainId`、`address`，可选 `pool` | 按钱包地址查询普通池仓位，分池展示本金状态和待领取收益 |
| `prepare_pos_pool_transaction` | `chainId`、`from`、`pool`、`action`，按操作传 `amount` | 为选定的一个普通池准备一笔钱包请求 |

### 矿池选择

`list_pos_pools` 返回 `pools[]`。每项包含 `pool`、`name`、`type`、`supportsPositions`、`supportedActions` 和[收益率及服务费](#矿池收益率和服务费)。普通池（`standard`）支持个人查询和四种操作。流动性质押池（`liquid`）对应值为 `false` 和 `[]`。工具说明提示收录不代表安全保证。

`pool` 为所选网络的 eSpace 矿池合约地址。列表和仓位结果均返回该字段供 Agent 原样回传。名称仅供展示。服务按 `chainId` 和地址匹配白名单，对流动性质押池、其他网络或未收录的地址拒绝个人查询和交易准备，并说明原因。

- `get_pos_pool_positions` 省略 `pool` 时，通过 Multicall3 一次查询该网络白名单内的全部普通池。指定时只读取该池。两种方式均返回 `positions` 数组。
- 交易准备必须指定一个 `pool`，不能省略或传 `all`。

### 流动性质押凭证

`list_pos_pools` 的 `pool` 始终标识质押入口合约。流动性质押池另返回 `receiptToken`，含 `address`、`symbol`、`decimals`，供 Agent 按网络和代币地址匹配[钱包资产](#资产总览返回结构)。入口与凭证同址时也保留该字段。普通池省略该字段。

| 主网矿池 | `pool` | `receiptToken` |
|---|---|---|
| [PHX V2](https://github.com/phx-verse/docs/blob/2f51d0b1dcae9049ba6aa8acd29ed027b83747dd/docs/Conflux/API/cCFX.md) | `0xa11ad495c3bf53c19368313a894ba49bc26e7f92` | cCFX，同址 |
| [Nucleon](https://github.com/DefiLlama/DefiLlama-Adapters/blob/03660cfcdb3c9570fb2b665a2e3e7c1c6a86028f/projects/nucleon/index.js) | `0x808f81acc4618a05c8253a7b41240468c08cd64c` | xCFX，`0x889138644274a7dc602f25a7e7d53ff40e6d0091` |
| [SHUI](https://evm.confluxscan.org/address/0x667ec4ffef55908f14363ede56195c419d4ded02?tab=contract-viewer) | `0x1858a8d367e69cd9e23d0da4169885a47f05f1be` | sCFX，同址 |

主网区块 `163078851` 只读核对了四个代理的实现地址。[Nucleon 入口](https://evm.confluxscan.org/address/0x43552f69d2513ad8477159918184b32cd61e4720?tab=contract-viewer)的 `getSettings()` 第六项指向 xCFX。三个凭证的 `symbol()` 和 `decimals()` 均与 [001 白名单](../001-token-whitelist/whitelist.md#主网1030)一致，精度均为 18。本轮三个池均仅供查询。

### 个人仓位

每项仓位标明 `pool` 和矿池名称。金额以 Drip 十进制整数字符串返回。本金按阶段互斥，当前操作上限单独列出，避免重复计入资产。

| `positions[]` 字段 | 含义 |
|---|---|
| `principal.staked` | 质押中的本金，含尚未满足解除条件的部分 |
| `principal.unstaking` | 已申请解除、尚未解锁的本金 |
| `principal.unlocked` | 已解锁待提取的本金 |
| `claimableRewards` | 当前可领取的收益 |
| `limits.unstake` | 当前最多可申请解除的本金，属于 `principal.staked` |
| `limits.withdrawPrincipal` | 当前最多可提取的本金，属于 `principal.unlocked` |

单池资产为三项本金与待领取收益之和。`limits` 只反映查询区块的操作上限，不参与加总。按白名单顺序返回范围内所有普通池，保留零本金但仍有收益的仓位。准备交易时重新核验。

### 统一交易准备

四种操作共用一个工具，以 `action` 区分。输入 Schema 和服务端均校验 `action` 与 `amount` 的组合，参数错误时不请求 RPC。

| `action` | 操作 | `amount` |
|---|---|---|
| `stake` | 质押 | 必填，指定金额或 `"all"` |
| `unstake` | 申请解除质押 | 必填，指定金额或 `"all"` |
| `withdraw_principal` | 提取本金 | 必填，指定金额或 `"all"` |
| `claim_rewards` | 领取全部收益 | 禁止传入，包括 `"all"`、空字符串和 `null` |

指定金额沿用 CFX 转账的 Drip 正整数十进制字符串。`"all"` 只表示[该操作当前允许的最大金额](spec.md#个人质押与交易准备)。领取收益时按合约执行时的可领取金额结算，预览金额仅作估计。

### 交易预览

预览标明 `chainId`、`from`、`pool`、矿池名称和 `action`。三种本金操作用 `requestedAmount` 保留用户输入，`amount` 返回本次操作的具体本金。领取收益省略这两个字段。

`expectedAssetChanges` 沿用 [005 的资产净变化结构](../005-swappi-swap/design.md#资产净变化)，只列本次成功执行时钱包预计发生的收付，金额用带正负方向的 Drip 十进制整数字符串。网络费单列在 `feeEstimate`。

| 操作 | [合约调用](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/contract/contracts/eSpace/eSpacePoSPool.sol#L177-L328) | 预计钱包收付 |
|---|---|---|
| 质押 | `increaseStake(uint64)`，随交易发送本金 | 支出质押本金 |
| 申请解除 | `decreaseStake(uint64)` | `[]`，本金进入解除队列，解锁后须另行提取 |
| 提取本金 | `withdrawStake(uint64)` | 收入提取的本金 |
| 领取收益 | `claimAllInterest()` | 收入当前查询到的可领取收益，执行时可能变化 |

解除和提取均返回当前操作上限。解除时另列受限本金、限制原因（质押期限、治理锁定或两者）及[预计解锁时间](#预计解锁时间)。受限本金为质押中本金减去可解除上限，排除用户主动留存的可解除本金。提取时区分个人已解锁本金和池内可支付金额。

沿用 [003 的钱包请求](../003-transfers/design.md#4-钱包交易请求)。`to` 为选定矿池，`data` 按表中方法编码，仅质押携带 `value`。执行后用 `get_transaction_status` 的 `assetChanges` 和 `networkFee` 核实收付与费用，不能用预览填补未知结果。

### 金额与网络费检查

1. 重新读取账户和选定池的链上数据。本金操作按每票金额 `U` 换算为正整数票数，检查 `uint64` 范围。指定金额必须是整票且不超过上限。最大解除或提取按[仓位上限](#仓位读取与核算)取值。领取收益时检查当前收益大于零。
2. 复用[交易估费](../../../internal/service/transaction.go)，按最终的 `from`、`to`、`data` 和适用的 `value` 调用 `eth_estimateGas`。Gas 估值和单价均须为正，预留 `⌈gas × gasPrice × 120 / 100⌉` Drip。
3. 返回前复查余额，`balanceCheck` 要求钱包已有 CFX 覆盖本金支出和预留费用。提取或领取时不能用预计收入抵扣网络费。估费失败、状态变化导致条件不满足或金额为零时返回脱敏错误，不输出 `walletRequest`。

**最大质押**　合约拒绝零票。对正余额 `B` 至少留 1 Drip 给网络费，从 `⌊(B − 1) / U⌋` 票开始。按实际票数估费，若余额不足以同时覆盖本金和预留费用，减一票重新编码和估费。第一个可支付的候选即为最大值。降到零票时提示不足一票。估费报错或超时则停止，不能据此推断应减少票数。指定金额不执行该递减流程。

**只读估费样本**　未指定发送账户，分别估算 1 票和 2 票。主网 PHX V1、ABC 分别为 593,391 和 654,036 Gas，测试网两池均为 593,391 Gas。样本只核对调用格式和估费可用性，不能替代实际账户估费。

## 资产总览返回结构

`get_asset_overview` 保留 `chainId` 和 `address` 两个输入。按[资产总览规则](spec.md#资产总览)区分钱包和协议资产。

| 字段 | 内容 |
|---|---|
| `assets[]` | 延续钱包资产列表，含原生 CFX 和已索引的 ERC-20（含流动性质押凭证） |
| `protocolAssets[]` | 按协议、资产和资金用途汇总。本轮只列普通池的 CFX 本金与待领取收益 |
| `walletTotalQuote` | 钱包资产中可估值部分的 USDT 小计 |
| `totalQuote` | 两个列表中可估值部分的 USDT 合计 |
| `valuationStatus` | 两个列表的估值完整性。缺价时保留数量并标记 `incomplete` |

`protocolAssets[]` 沿用钱包资产项的数量和估值字段，增加 `protocol` 和 `role`。本轮 `protocol` 为 `pos_pool`，`role` 为 `principal` 或 `claimable_rewards`。本金汇总所有普通池的三个本金阶段。每池明细和操作上限见[个人仓位](#个人仓位)。

只关心钱包估值的调用方改读 `walletTotalQuote`。协议项只列非零金额，无仓位时返回 `[]`。按 [002 的精度规则](../002-wallet-balance/design.md#金额与估值)分别用精确有理数累计小计和合计，最后格式化，避免重复加总或逐项舍入造成误差。

## 普通池合约与期限

主网地址取自[矿池部署清单](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/contract/scripts/eSpacePoolList.json#L22-L31)，测试网地址取自[治理矿池清单](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/contract/gov_pools.json#L68-L80)。下表为两网只读样本，期限单位为区块。

| 网络与区块 | 普通池 | eSpace 合约 | 质押后可申请解除的等待期 | 申请后的解锁期 |
|---|---|---|---:|---:|
| 主网 `163078394` | PHX V1 | `0x3cbc6F7D406fe9701573FE6DdF28f4F17b5d46A3` | 936,000 | 72,000 |
| 主网 `163078394` | ABC | `0xb6Eb7AA86f3886b6eDc0fC1C826221b1fb26e437` | 1,123,200 | 86,400 |
| 测试网 `271794345` | e-test5 | `0x102e78b92Be30e94203Adf676f50563cbe3A5525` | 1,126,800 | 90,000 |
| 测试网 `271794345` | e-test6 | `0x1E91e86C7f48DDAB885d0f21b2F83965a549E233` | 1,126,800 | 90,000 |

### 每票金额核验

按网络校验 RPC 链 ID、[Multicall3](../005-swappi-swap/design.md#报价与选路) 和普通池部署。[参考合约](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/contract/contracts/eSpace/eSpacePoSPool.sol#L404-L421)允许调整每票金额，未提供公开读取方法。首批四个池白名单均配置每票 1,000 CFX，涉及非零票数换算时在同一区块核实。

- 用一次独立的 `eth_call` 调用 Multicall3 的 `aggregate3Value`，合并所需普通池的 `increaseStake(1)` 模拟。每池按配置金额须成功，按 1 CFX 须因金额不符回退。检查返回结构和执行结果，不从错误文本提取每票金额。未通过则停止依赖该数据的查询或交易准备。
- 模拟不使用用户账户，不生成钱包请求。与仓位读取分开，避免模拟中的临时余额和仓位变化影响核算。无本金换算时省略，如持仓全部为零或仅领取收益。
- 主网区块 `163080006`、测试网区块 `271795973` 各用一次聚合模拟，两池的四项结果均符合预期。仅进行 RPC 只读模拟，未签名或广播。

### 预计解锁时间

[解除申请入队](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/contract/contracts/eSpace/eSpacePoSPool.sol#L220-L233)时，合约按执行区块加 `_poolUnlockPeriod()` 确定解锁高度。[参考前端](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/interface/src/utils/index.js#L35-L49)按 eSpace 每块 1 秒换算。上表区块往前数一个解锁期，PHX V1、ABC 和两个测试池的实际用时分别为 75,375、91,999 和 83,230 秒。

解除预览读取所选池的解锁期 `P`，返回 `unlockPeriodBlocks` 和预计解锁时间 `estimatedUnlockAt`（UTC）。假设申请在当前区块 `H` 附近执行，额外查询一次同网络的区块 `H − P`。用最近 `P` 个区块间隔的实际耗时估计等待时长，预计解锁时间为 `T(H) + [T(H) − T(H − P)]`，其中 `T` 为区块时间戳。

若仅历史时间样本不可用，沿用参考前端每块 1 秒的估算并标明为粗估。无法核实矿池解锁期时不生成请求。实际解锁以合约队列为准，解锁不保证池内资金充足，提取前须复查上限。

## 仓位读取与核算

`get_asset_overview` 按[资产总览规则](spec.md#资产总览)读取全部白名单普通池的仓位。`get_pos_pool_positions` 按[矿池选择](#矿池选择)确定查询范围。

固定主链区块哈希，将下表的仓位子调用合并为一次 [Multicall3 聚合调用](../../../internal/infra/rpc/multicall.go)。需要[核验每票金额](#每票金额核验)时，全网所选池合计增加一次 `eth_call`。返回前复核区块仍在主链，重组时丢弃整批结果。获取和复核区块、部署核验及访问 ConfluxScan 的请求另计。

| 工具 | 读取内容 | 首批每网查询全部普通池 |
|---|---|---|
| `get_asset_overview` | 每池读取 `userSummary(address)`、`userInterest(address)`，另查一次钱包 `getEthBalance(address)` | 5 项，1 次 `eth_call` |
| `get_pos_pool_positions` | 每池读取 `userSummary(address)`、`userInterest(address)`、`userLockInfo(address)`、`withdrawableCfx()` | 8 项，1 次 `eth_call` |

对仓位子调用设置 `allowFailure=false`。任一子调用回退时整批失败。校验响应数量、成功标记和各池 ABI 返回值。空响应、格式异常或数值矛盾均返回错误。总览不返回部分结果。矿池列表的收益率和服务费单独查询。

按[参考合约](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/contract/contracts/eSpace/eSpacePoSPool.sol#L211-L258)核算，先验证 `locked ≤ available` 和 `available + unlocked ≤ votes`。每票金额按池核实，票数和 Drip 均用整数计算。

- 质押中、解除中、已解锁的票数依次为 `available`、`votes - available - unlocked`、`unlocked`，三者之和等于 `votes`。待领取收益单独取 `userInterest`。
- 可解除票数同时受已到期票数 `locked` 和治理锁定限制。治理锁定金额向上折算为需保留的整票数，从 `available` 中扣除后与 `locked` 取较小值，最低为零。
- 可提取票数取 `unlocked` 和矿池 `withdrawableCfx` 向下折算的整票数中的较小值。

### 资产总览的 CFX 余额来源

[002 的钱包持仓查询](../002-wallet-balance/design.md#持仓查询)依赖 ConfluxScan 索引。质押刚执行时，旧钱包余额与新仓位相加会重复计入本金。提取或领取收益后也可能暂时漏计到账金额。

- 将钱包原生 CFX 与普通池本金、收益放在同一批次读取。用 Multicall3 的 `getEthBalance` 返回值作为钱包 CFX 数量。即使索引滞后或缺少原生币记录，也不额外计入索引余额或按零补齐。链上读取失败时整个总览报错。
- ERC-20 余额（含流动性质押凭证）及 USDT 价格仍取自 ConfluxScan。钱包 CFX、池内本金和待领取收益共用同一份 CFX 报价，沿用 [002 的价格有效性规则](../002-wallet-balance/design.md#金额与估值)。
- 顶层 `balanceSource` 调整为 `mixed`，在资产项标明对应来源。链上区块号和哈希只对应钱包原生 CFX 和普通池仓位，索引覆盖提示、查询时间与报价更新时间单独保留。

### 两网只读核对

每组使用同一账户和区块哈希，对比聚合与单独查询的结果。钱包原生 CFX 以 `eth_getBalance` 独立核对，两个样本余额均为正数。

| 网络 | 普通池 | 资产总览所需读取 | 个人仓位所需读取 |
|---|---|---|---|
| 主网 | PHX V1、ABC | 区块 `163077867`，5/5 一致 | 区块 `163077261`，8/8 一致 |
| 测试网 | e-test5、e-test6 | 区块 `271793819`，5/5 一致 | 区块 `271793205`，8/8 一致 |

## 矿池收益率和服务费

`list_pos_pools` 保留各池公布的年化口径，单列对质押收益收取的服务费。对能核实的值使用百分数十进制字符串，例如 `"7.34"` 表示 7.34%。不根据费率推算用户净收益。

| 字段 | 含义 |
|---|---|
| `annualizedRate.percent` | 矿池公布的年化收益率，缺失或无法核实时为 `null` |
| `annualizedRate.kind` | `apr` 表示单利年化，`apy` 表示含复利的年化，计算方式未核实时为 `unknown` |
| `annualizedRate.feeBasis` | `gross` 表示扣费前，`net` 表示扣费后，无法核实时为 `unknown` |
| `serviceFeePercent` | 从质押收益中收取的服务费比例，无法核实时为 `null`。仅确定免收时返回 `"0"` |

按实际计算方式判断口径，不能仅依据方法名。口径不同或未知时，工具说明提醒 Agent 不能直接据此判断哪个池的到手收益更高。

列表从本地白名单读取，查询时按池和 ABI 读取可核实的指标。eSpace 合约读取用 Multicall3，独立的费率调用允许单项失败。整批不可用时仍保留静态列表。与[仓位读取](#仓位读取与核算)分开处理，不能用缺失的收益率代替个人待领取收益。

### 补充读取 Core Space 费率

仅 `list_pos_pools` 为白名单中的矿池补查同网络的 Core Space。MCP 仍只接受 eSpace 的 `1030` 和 `71`。个人仓位、资产总览、交易准备和结果核验不依赖 Core Space。

- 主网 `1030` 对应 Core `1029`，测试网 `71` 对应 Core `1`。校验链 ID 后固定已执行的 Core epoch，通过该网络的 [Multicall3](https://github.com/Conflux-Chain/conflux-documentation/blob/1d54192c95a8d86e15614d16d3810e5042a9afff/docs/core/build/sdks-and-tools/tools.md#deployed-contracts) 将白名单合约读取合并为一次 `cfx_call`。只读公开数据，不传用户地址。
- 先核对桥、eSpace 入口和上游池的关联，再采用分成和年化数据。子调用失败、关联不符或计费规则无法核实时，仅将受影响字段标为未知。
- 整批超时、限流或响应无效时，保留列表和已核实的 eSpace 数据。不拆成逐项请求，不跨网回退。
- 直接采用 eSpace 合约公布的年化时，不用上游年化覆盖它。服务费须核实从上游到用户的各层分成。各层留给用户的比例相乘得到最终分成，计算时保留整数分子和分母。

Nucleon、SHUI、e-test5、e-test6 的分账规则和只读样本见 [Issue #22](https://github.com/Conflux-Chain/conflux-mcp-defi/issues/22)。

下表为主网 eSpace 区块和 Core Space epoch `163079363` 的历史样本。[普通池的桥](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/contract/scripts/eSpacePoolList.json#L22-L31)与 [PHX V2 的桥](https://github.com/phx-verse/conflux-pos-pools/blob/9d6de5ab1b576f76e9ca26f614991581ff066d28/pools.json)均已核对目标地址。

| 矿池 | 上游分给该桥的比例 | 后续分配 |
|---|---:|---|
| PHX V1 | 92% | eSpace 合约全额分配收到的收益。桥的完整转付规则尚未核实 |
| ABC | 92% | [桥](https://confluxscan.org/address/cfx:aca9fcd5z8jrm9sav9xjw95zz11xnw4312w3tdm1v0?tab=contract-viewer)全额转付，eSpace 合约全额分配，合计服务费 8% |
| PHX V2 | 100% | [桥](https://github.com/phx-verse/v2-core/blob/ba25ebc93fea1a5c34a36c63c0f0aebef75540bb/src/Core/CCFXBridge.sol#L77-L86)抽取 `poolShareRatio() / RATIO_BASE()`，样本为 10% |

PHX V1 和 PHX V2 共用上游池，分成不同。用上游 `_userShareRatio(address)` 按桥地址读取，不能把矿池默认分成套用到所有桥。

### 流动性质押池的数据来源

兑换比率只反映当前一份凭证对应的 CFX，不能直接作为年化收益率。主网区块 `163078851` 核验结果如下。

| 矿池 | 可核实的信息与限制 |
|---|---|
| PHX V2 | `cfxRatio()` 给出兑换比率。[项目文档](https://github.com/phx-verse/docs/blob/2f51d0b1dcae9049ba6aa8acd29ed027b83747dd/docs/Conflux/PoolV2.md#handling-fee)用于交叉核对费率，文档示例年化不能用作实时报价 |
| Nucleon | `XCFX_burn_estim(10^18)` 第一项为赎回 1 xCFX 可得的 Drip。入口和凭证均未直接给出年化和服务费。[公开年化接口](https://github.com/phx-verse/conflux-pos-pools/blob/9d6de5ab1b576f76e9ca26f614991581ff066d28/pages/api/nucleonAPY.ts#L8)两次查询超时，未能验证返回值和口径，暂按未知处理 |
| SHUI | [合约](https://evm.confluxscan.org/address/0x667ec4ffef55908f14363ede56195c419d4ded02?tab=contract-viewer)的 `poolAPY()` 读到 `1000`，与起始区块尚未设置时返回的默认值相同。无法排除默认值时标为未知 |

[PHX V2 桥的 `poolAPR()`](https://github.com/phx-verse/v2-core/blob/ba25ebc93fea1a5c34a36c63c0f0aebef75540bb/src/Core/CCFXBridge.sol#L57-L75)给出近期每小时平均收益比例，精度为 `10⁹`。在 Core Space epoch `162474563`、`162992963`、`163079363` 分别读到 `8482`、`10333`、`11389`。历史变化不能证明最新一次更新时间。参照[矿池列表的展示公式](https://github.com/phx-verse/conflux-pos-pools/blob/9d6de5ab1b576f76e9ca26f614991581ff066d28/utils/contractInfos.ts#L239-L243)，按每年 8,760 小时复利折算为费前 APY，不把小时收益率直接标作年化。

### 普通池的核验依据

[参考矿池合约](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/contract/contracts/PoSPool.sol#L469-L487) 的 `poolAPY()` 按总奖励和质押量随时间的累积值做线性年化。[桥合约](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/contract/contracts/eSpacePoolBridge.sol#L69-L82) 分别同步年化和转入分成后的收益。[eSpace 参考实现](https://github.com/conflux-fans/pos-pool/blob/d75b79e0f78a3f5c2efcc0200cd1e77558f5cf56/contract/contracts/eSpace/eSpacePoSPool.sol#L103-L109) 在本层全额分配。仅凭本层分成比例无法确定用户承担的总服务费。

| eSpace 只读样本 | `poolAPY()` | `poolUserShareRatio()` | `userShareRatio()` |
|---|---|---|---|
| 主网 ABC，区块 `163077522` | 734 | 9200 | 10000 |
| 测试网 e-test5，区块 `271793471` | 8608 | 9600 | 空数据 |

表中为合约原始值。参考实现的年化原值除以 100 得到百分数。空数据不代表零，分成字段存在差异时须核实对应部署的实际分配规则。

## 服务分层与配置

| 层次 | 职责 |
|---|---|
| `internal/mcp` | 注册只读工具，定义输入和输出 Schema，更新资产总览说明和错误提示。拒绝额外的交易参数，不回显敏感输入 |
| `internal/service` | PoS 服务按网络和池校验范围，统一计算仓位、操作上限和交易预览。`AssetService` 复用仓位核算并负责估值。`TransactionService` 沿用 [005 的收付核验](../005-swappi-swap/design.md#通用收付核验) |
| `internal/infra` | 按网络维护部署与合约 ABI，复用 eSpace RPC、Multicall3 和 Scan 客户端。独立的 Core Space 客户端只提供矿池公开指标查询 |
| `cmd/defi-mcp` | 组装依赖，按网络独立执行部署核验。遵循 [Go 配置规范](../../standards/go-configuration.md)，两网可选的 Core RPC 地址及默认值见 [配置示例](../../../.env.example) |

## 验证边界

- **模拟测试**　按 [Spec 验收标准](spec.md#验收标准)覆盖每票金额变化、金额和费用边界、治理锁定重叠、部分提取、执行时收益变化、估值去重和单项数据异常。解码四种钱包请求，核对目标、票数、金额与预览。验证错误、超时和链 ID 不符时的处理。
- **MCP 验证**　通过标准客户端检查工具发现、Schema、结构化响应与 JSON 文本一致性，回归原有交易核验和钱包资产字段。核对 Core Space 不可用时的影响范围。
- **真实网络只读验证**　按网络分别核对部署、仓位、估费和总览。用历史交易及收据、Trace 检查实际收付，缺少可核实样本时明确列为未验证。本文的合约读取和模拟估费仅作为设计依据。
