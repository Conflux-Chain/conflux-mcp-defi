# 009 · ERC-20 交易准备安全检查设计

已确认 · [Spec](spec.md) · [架构分层](../../architecture.md#3-架构分层) · [MCP 工具规范](../../standards/mcp-tool-spec.md)

## 白名单标记

`prepare_erc20_transfer` 和 `prepare_erc20_approval` 成功时，结果顶层始终包含布尔值 `isWhitelisted`，与[资产总览](../002-wallet-balance/spec.md#返回内容)含义一致。一次操作只涉及一个代币，Agent 可直接判断该合约是否收录，无需遍历 `warnings`。

MCP 层用同一条文案填写工具描述和输出字段说明，Service 仅返回布尔值。

| `isWhitelisted` | Agent 如何解读 |
|---|---|
| `false` | 未收录。请用户在交给钱包前核对网络（`chainId`）和代币合约地址（`token`） |
| `true` | 已收录。不能据此判断合约、收款人或被授权方安全 |

Service 按 `chainId` 选择[本地白名单](../../../internal/service/token_whitelist.go)，按地址匹配，忽略十六进制字母大小写，无需读取名称和符号。收录状态不影响钱包请求的生成。

ERC-20 转账结果嵌入原有 `TransferPreparation`，授权准备结果直接增加该字段。两处均使用不带 `omitempty` 的 `bool`，确保 `false` 出现在结构化结果和文本 JSON 中。CFX 转账和授权查询的输出 Schema 保持不变。

## 先模拟，再估费

按下表串行检查。正常准备从 5 次 RPC 增至 6 次，共用原有 25 秒时限。模拟未通过时跳过最后 3 次费用相关调用，避免估费错误掩盖合约返回的失败原因。

| 调用顺序 | RPC | 用途 |
|---|---|---|
| 1 | `eth_getCode` | 检查代币合约代码 |
| 2 | `eth_call` | 转账核对 `balanceOf`，授权读取 `allowance` |
| 3 | `eth_call` | 模拟本次 `transfer` 或 `approve`，仅标准 `true` 通过 |
| 4–6 | `eth_estimateGas`、`eth_gasPrice`、`eth_getBalance` | 按[原规则](../008-transfer-approval-errors/design.md#余额检查顺序)估费并检查 CFX 余额 |

Service 按目标金额编码一次。模拟、估费和钱包请求共用同一组 `from`、`to`、`data`，其中 `to` 是代币合约。使用发起账户直接调用合约，避免 Multicall3 转发改变 `msg.sender`。模拟读取 `latest`，后续链上状态仍可能变化。

## 结果判定

| 证据 | 处理 |
|---|---|
| 成功响应 | 严格读取一个 32 字节 ABI 字。整数 1 通过，0 表示明确失败，其余值、空返回及编码异常均无法核实 |
| 合约回退 | RPC 层对 `eth_call` 和 `eth_estimateGas` 使用相同的 `RevertError` 识别规则，回退数据只供内部判断 |
| 超时或节点异常 | 提示相应环节未完成，不从节点错误文本推断回退原因 |

读取余额或额度失败仍按查询错误处理。所有失败沿用 [008 的错误处理](../008-transfer-approval-errors/design.md#错误如何传给-agent)，仅向 Agent 提供脱敏提示。

### 非零授权调整

将非零额度改为另一非零额度时，目标 `approve` 在模拟或估算 Gas 时确认回退，均按 [008 的授权诊断](../008-transfer-approval-errors/design.md#非零授权调整)处理。仅在回退原因不明时追加一次撤销模拟，复用同一布尔值检查。计入这次诊断后，模拟回退共需 4 次 RPC，估算 Gas 回退共需 5 次。

成功响应中的空返回 `0x` 表示无法核实结果，直接停止。已确认回退且回退数据为 `0x` 时，按回退原因不明处理。

## 两网只读调研

下表记录设计阶段的链上样本。地址见[代币白名单](../001-token-whitelist/whitelist.md)。

| 调用 | 主网 1030 | 测试网 71 |
|---|---|---|
| 每个白名单合约模拟转账 0、授权 0 和授权 1 个最小单位 | 区块 `163089198`，17 个合约共 51 次均返回标准 `true` | 区块 `271805113`，12 个合约共 36 次均返回标准 `true` |
| 直接模拟 USDT 和 USDT0 授权给零地址，验证回退识别 | 区块 `163089547`，均返回错误码 3 和 `Error(string)` | 区块 `271805433`，均返回错误码 3，分别为 `Error(string)` 和 `ERC20InvalidSpender` |

零地址仅用于直接探测 RPC，MCP 仍在参数校验时拒绝。样本未覆盖所有金额、非标准代币或强制归零规则。工具验收另行记录。
