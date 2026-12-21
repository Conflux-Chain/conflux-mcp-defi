# 004 · ERC-20 授权管理设计

已完成核验 · [Spec](spec.md) · [技术架构](../../architecture.md) · [MCP 工具规范](../../standards/mcp-tool-spec.md)

## 1. MCP 工具

| 工具 | 作用 | 属性 |
|---|---|---|
| `get_erc20_allowance` | 查询 owner 对 spender 的当前 ERC-20 授权额度 | 只读 |
| `prepare_erc20_approval` | 校验并生成目标额度对应的标准 `approve` 钱包交易请求 | 只读 |

`prepare_erc20_approval` 的 `amount` 表示最终目标额度。传入 `0` 即撤销授权，不增加单独的 revoke 工具。两个工具均通过 `outputSchema` 返回结构化结果，并在文本内容中返回相同 JSON。

## 2. MCP 输入

### `get_erc20_allowance`

```json
{
  "chainId": 1030,
  "owner": "0x...",
  "token": "0x...",
  "spender": "0x..."
}
```

### `prepare_erc20_approval`

```json
{
  "chainId": 1030,
  "owner": "0x...",
  "token": "0x...",
  "spender": "0x...",
  "amount": "1000000"
}
```

MCP 层校验十六进制 EVM 地址和十进制非负整数文本。`amount` 不接受 `all`、`unlimited` 或小数。解析成功后传给 Service 的 `*big.Int`，查询工具不需要金额。

## 3. Service 接口

授权 Service 使用直接参数，不封装只有少量字段的请求结构体。

```go
type ApprovalService struct {
    source infrarpc.Caller
    now    func() time.Time
}

func NewApprovalService(source infrarpc.Caller) *ApprovalService

func (s *ApprovalService) GetERC20Allowance(
    ctx context.Context,
    chainID int,
    owner common.Address,
    token common.Address,
    spender common.Address,
) (ERC20Allowance, error)

func (s *ApprovalService) PrepareERC20Approval(
    ctx context.Context,
    chainID int,
    owner common.Address,
    token common.Address,
    spender common.Address,
    targetAllowance *big.Int,
) (ApprovalPreparation, error)
```

`targetAllowance` 必须非 nil 且非负。目标额度为零时即为撤销授权。`ERC20Allowance` 返回网络、owner、Token、spender、当前额度和查询时间。`ApprovalPreparation` 额外返回目标额度、当前额度、费用估算、钱包请求和查询时间。

## 4. 链上读取与交易构造

1. 校验 `chainId`、owner、Token 和 spender。只接受 `1030` 和 `71`，三个地址均不能为零地址。
2. 调用 `eth_getCode` 确认 Token 合约存在。
3. 使用标准 ABI `allowance(address,address)` 通过 `eth_call` 读取当前额度。查询和准备都必须完成此读取。
4. 准备时编码标准 ABI `approve(address,uint256)`，交易使用 owner 作为 `from`、Token 合约作为 `to`，数据为 ABI 编码，省略 `value`。
5. 使用 `eth_estimateGas`、`eth_gasPrice` 和 `eth_getBalance` 检查交易可估算以及 owner 是否有足够 CFX 支付网络费。费用安全余量沿用转账准备的整数计算规则。
6. 返回 `eth_sendTransaction` 形式的钱包请求，不填充 nonce、gas、gasPrice、EIP-1559 费用字段或交易类型。

Token 可通过合约地址指定，查询和准备不依赖白名单状态，也不读取 Token 余额。

## 5. 零额度前置处理

某些 Token 要求非零 allowance 修改前先设为零。Service 先尝试估算目标额度的 `approve`。

- 目标额度为零，直接按正常流程估算。
- 当前额度和目标额度均为非零，目标额度估算失败时，再估算 `approve(spender, 0)`。
- 零额度估算成功时，返回可识别的“需要先撤销授权”错误，不输出目标额度交易请求。
- 两次估算均失败时，返回通用的交易不可估算错误，不暴露上游响应。

本轮不生成零额度和目标额度的多笔交易，也不在 Service 内保存中间状态。

## 6. ABI 与公共辅助代码

在 `internal/service` 复用现有 ERC-20 ABI，补充 `allowance` 和 `approve` 方法。将原 TransferService 使用的原生余额读取、gas 和 gas price 估算、网络费计算抽取到共享的只读交易准备辅助代码，避免授权和转账出现两套费用逻辑。

计划文件职责如下：

| 文件 | 职责 |
|---|---|
| `internal/service/approval.go` | `ApprovalService`、授权结果类型、授权校验和交易准备 |
| `internal/service/transaction.go` | 共享原生余额、gas、gas price 和网络费估算辅助函数 |
| `internal/service/transfer.go` | 复用共享辅助函数，保留转账和交易状态逻辑 |
| `internal/mcp/approval.go` | 两个授权工具的 Schema、调用转换和结果输出 |
| `internal/mcp/server.go` | 组装授权工具注册依赖 |
| `cmd/defi-mcp/main.go` | 创建 ApprovalService 并注入 MCP Handler |

现有 `NewHandlerWithTransfer` 保留兼容性，新增同时接收 TransferService 和 ApprovalService 的组装入口。现有无转账服务的测试和资产工具不受影响。

## 7. 错误处理

参数校验失败在 MCP 层停止请求。Service 层遇到 Token 不存在、allowance 无法读取、gas 估算失败、网络费不足或零额度前置条件时返回脱敏错误，MCP 统一返回 `isError: true`，不输出钱包交易请求。

错误文本只说明校验失败、链上数据不可读、费用不足或需要先撤销授权，不包含内部堆栈、私密数据和未脱敏 RPC 响应。

## 8. 测试设计

### 单元测试

- 校验两网 chainId、owner、Token、spender 和金额边界。
- 验证 `allowance` 与 `approve` ABI 编码和十进制额度解析。
- 查询返回当前额度和查询时间。
- 准备返回当前额度、目标额度、费用估算和 `eth_sendTransaction` 请求。
- 验证不读取 Token 余额，Token 余额不足不影响授权准备。
- 验证 CFX 网络费不足、Token 合约不存在、allowance 读取失败和 gas 估算失败。
- 验证需要先归零的 Token 返回明确错误，不产生多笔交易。
- 验证 MCP 工具发现、Schema、只读声明、结构化响应和错误脱敏。

### 真实网络只读核验

- 主网 `1030` 和测试网 `71` 各查询一个已部署的 ERC-20 allowance。
- 使用有足够 CFX 的公开地址完成授权交易估算和钱包请求检查。
- 使用 `amount: "0"` 验证撤销交易的 ABI 数据。
- 不签名、不广播、不发送授权交易，不以准备成功推断授权已生效。

集成测试位于 `internal/service/approval_integration_test.go`，使用 `integration` build tag，默认测试不会执行。RPC 地址复用 `DEFI_MCP_RPC_MAINNET_URL` 和 `DEFI_MCP_RPC_TESTNET_URL`，未设置时使用两网官方 RPC。测试先直接调用 `eth_chainId` 核对 endpoint 与预期网络，显式配置的 endpoint 不可用或网络不匹配时失败，默认 endpoint 不可用时按现有集成测试约定跳过。owner、Token 和 spender 可分别通过 `DEFI_MCP_APPROVAL_<NETWORK>_{OWNER,TOKEN,SPENDER}` 覆盖，覆盖值必须是 `0x` 前缀的 20 字节 EVM 地址。默认 owner 是两网均有 CFX 余额的公开 EOA `0x69a44e15f5718853e757866d000a98141d49da0d`，可直接作为钱包请求的 `from`，但测试从不使用它签名或广播。服务调用由 recording caller 限制为 `eth_getCode`、`eth_call`、`eth_estimateGas`、`eth_gasPrice` 和 `eth_getBalance`，endpoint 的 `eth_chainId` 预检不经过该 caller。

### Task 4 核验记录

2026-12-21 在 Windows、Go 1.27.0 上运行 `go test -tags=integration ./internal/service -run TestERC20ApprovalReadOnlyIntegration -count=1 -v`。主网 allowance 为 `0`，gas 为 `38994`，预留网络费为 `935856000000000`；测试网 allowance 为 `0`，gas 为 `26865`，预留网络费为 `644760000000000`。两网均返回目标额度为 `0` 的标准 `approve` 请求。调用序列只包含允许的五种 RPC 方法，未调用签名、广播或交易发送方法。
