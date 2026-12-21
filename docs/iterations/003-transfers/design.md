# 003 · CFX、ERC-20 转账及转账结果核验设计

已确认并实现 · 2026-12-21 · [Spec](spec.md) · [技术架构](../../architecture.md)

## 1. MCP 工具

| 工具 | 作用 | 属性 |
|---|---|---|
| `prepare_cfx_transfer` | 校验 CFX 转账，检查余额和费用，生成钱包交易请求 | 只读 |
| `prepare_erc20_transfer` | 校验 ERC-20 转账，检查代币余额和费用，生成钱包交易请求 | 只读 |
| `get_transaction_status` | 按网络和交易哈希查询交易生命周期、执行结果和区块安全性 | 只读 |

服务只读取链上数据。插件钱包负责账户选择、费用补全、签名和广播。

## 2. 准备工具输入

### CFX

```json
{
  "chainId": 1030,
  "from": "0x...",
  "to": "0x...",
  "amount": "1000000000000000000"
}
```

`amount` 使用十进制最小单位整数文本，或使用 CFX 专用值 `all`。工具描述明确说明这两种输入。服务内部将明确金额解析为 `big.Int`。

### ERC-20

```json
{
  "chainId": 1030,
  "from": "0x...",
  "to": "0x...",
  "token": "0x...",
  "amount": "1000000"
}
```

ERC-20 的 `amount` 只接受十进制最小单位整数文本，不接受 `all`。

两种工具都校验 `chainId`、EVM 地址和零地址。服务不接受任意 calldata、私钥、助记词或签名数据。

## 3. Service 接口

准备 Service 使用直接参数，不额外封装只有少量字段的请求结构体。

```go
func (s *TransferService) PrepareCFXTransfer(
    ctx context.Context,
    chainID int,
    from common.Address,
    to common.Address,
    value *big.Int,
) (TransferPreparation, error)

func (s *TransferService) PrepareCFXTransferAll(
    ctx context.Context,
    chainID int,
    from common.Address,
    to common.Address,
) (TransferPreparation, error)

func (s *TransferService) PrepareERC20Transfer(
    ctx context.Context,
    chainID int,
    from common.Address,
    to common.Address,
    token common.Address,
    amount *big.Int,
) (TransferPreparation, error)
```

`PrepareCFXTransfer` 只接受非 nil、非负的明确金额。`PrepareCFXTransferAll` 计算实际金额后调用 `PrepareCFXTransfer`。两者共用私有地址、网络、余额和费用校验。ERC-20 的 nil 金额直接返回参数错误。

MCP 层解析 `amount`。数字文本调用明确金额方法，`all` 调用 `PrepareCFXTransferAll`。解析和校验失败时不访问需要构造交易的上游接口。

## 4. 钱包交易请求

准备结果包含 `chainId`、规范化地址、资产信息、请求金额、实际转出金额、余额检查、费用估算、查询时间和 `walletRequest`。

`walletRequest` 采用插件钱包的 `eth_sendTransaction` 形式。

- CFX 提供 `from`、`to`、`value`
- ERC-20 提供 `from`、代币合约作为 `to`，以及标准 `transfer(address,uint256)` ABI 数据
- 金额在钱包请求中使用 EVM 十六进制数量或 ABI 编码
- 请求不填充 `nonce`、`gas`、`gasPrice`、EIP-1559 费用字段或 `type`

`chainId` 保留在 MCP 业务结果中。调用方必须让钱包处于相同网络并使用对应的 `from` 账户。服务不自动切换网络，也不调用钱包。

## 5. CFX 全部转出

`PrepareCFXTransferAll` 读取 `from` 的 CFX 余额，估算本次转账的 gas 和当前 gas price，按整数运算预留网络费，再将扣除预留费用后的具体金额传给 `PrepareCFXTransfer`。

实现步骤如下。

1. 读取原生余额。
2. 使用相同的 `from`、`to` 和零值 `value` 估算 gas，读取 gas price。
3. 按 `120/100` 的固定整数安全余量计算费用预留。
4. 计算候选转出金额并重新估算，最多迭代三次，直到费用和金额稳定。
5. 候选金额不为正或估算失败时返回工具错误。

预留费用、估算时间和实际钱包确认费用分开返回。钱包可能基于最新状态重新估算费用，最终确认页是用户判断的依据。精确金额方法会再次检查余额和费用，防止计算期间链上状态变化造成不可提交请求。

## 6. 余额和 ERC-20 校验

- CFX 明确金额检查原生余额是否覆盖转账金额和预估网络费。
- CFX 全部转出检查扣除预留费用后仍有正的转出金额。
- ERC-20 通过 `balanceOf(from)` 检查代币余额，并用原生 CFX 余额覆盖预估网络费。
- ERC-20 交易通过 `eth_estimateGas` 验证标准 `transfer` 可以执行。合约不存在、余额不足、调用回退或上游数据不完整时不生成钱包请求。
- 所有金额使用 `big.Int` 和十进制文本处理，禁止浮点数。

## 7. `get_transaction_status`

输入只有 `chainId` 和 `txHash`。服务按以下顺序查询。

1. 查询交易收据。
2. 收据不存在时查询交易对象。
3. 两者都不存在返回 `not_found`，附带可能原因和客户端可重新发送的建议。
4. 找到交易但没有收据返回 `pending`。
5. 收据 `status` 为成功返回 `executed`，为失败返回 `failed`。

已上链交易额外查询最新区块、`safe` 区块和 `finalized` 区块。确认数按交易区块到最新区块计算。`safe` 和 `finalized` 分别返回已达到、未达到或数据源不可用。未上链交易的确认数和安全性状态标记为不适用。

当前 RPC 不支持 `safe` 或 `finalized` 标签时，不改变交易生命周期状态，只将对应安全性信息标记为不可用。交易收据状态缺失、格式无效或网络查询失败时返回脱敏工具错误。

## 8. 分层与文件

| 文件 | 职责 |
|---|---|
| `internal/infra/rpc/client.go` | 按 chainId 路由 eSpace RPC，封装请求、超时、响应校验和安全区块标签 |
| `internal/service/transfer.go` | 地址、金额、资产、余额和费用校验，构造钱包请求，计算全部转出金额，核验交易状态 |
| `internal/mcp/transfer.go` | 注册三个工具、定义 Schema、转换响应和脱敏错误 |
| `cmd/defi-mcp/config.go` | 加载两网 RPC URL |
| `cmd/defi-mcp/main.go` | 组装 RPC 客户端和 TransferService |

Service 不依赖 MCP 或 HTTP 类型。RPC 层不依赖 Service 和 MCP。ABI 编码放在 Service 的专用辅助代码中，避免开放任意合约调用。

## 9. RPC 和配置

新增两个可选配置，默认使用 Conflux eSpace 官方 RPC。

| 配置项 | 默认值 |
|---|---|
| `DEFI_MCP_RPC_MAINNET_URL` | `https://evm.confluxrpc.com` |
| `DEFI_MCP_RPC_TESTNET_URL` | `https://evmtestnet.confluxrpc.com` |

主要只读方法包括 `eth_getBalance`、`eth_getCode`、`eth_call`、`eth_estimateGas`、`eth_gasPrice`、`eth_getTransactionByHash`、`eth_getTransactionReceipt`、`eth_blockNumber` 和带 `safe`、`finalized` 标签的区块查询。服务按 chainId 选择唯一端点，禁止跨网回退。

## 10. 测试

- RPC 客户端测试两网路由、参数编码、JSON-RPC 错误、超时、空结果、状态缺失和 safe/finalized 不可用。
- Service 测试地址、网络、零地址、金额整数、CFX 明确金额、CFX 全部转出、ERC-20 ABI、余额不足、gas 估算失败和任意 calldata 拒绝。
- 状态测试覆盖 `not_found`、`pending`、`executed`、`failed`、确认数计算和安全区块状态。
- MCP 集成测试覆盖三个工具发现、Schema、只读声明、钱包请求结构、结构化响应和错误脱敏。
- 真实网络只执行读取、估算和交易状态查询，不签名、不广播、不发送任何资产。

## 11. 已确认的设计取舍

1. CFX 和 ERC-20 使用不同的准备工具，Service 也使用不同的准备方法。
2. Service 使用直接参数，CFX 全部转出由 `PrepareCFXTransferAll` 计算金额后调用 `PrepareCFXTransfer`。
3. `amount` 在 MCP 层使用数字文本或 `all`，Service 内部使用 `big.Int`。
4. 交易查询使用通用的 `get_transaction_status`，状态为 `not_found`、`pending`、`executed`、`failed`，并补充确认数、safe 和 finalized 信息。
5. 钱包请求使用 `eth_sendTransaction`，省略 nonce、gas 和费用字段。

已完成任务规划和实现，验收记录见 [Spec](spec.md#验收记录)。
