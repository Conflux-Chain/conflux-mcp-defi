# 009 · ERC-20 交易准备安全检查实施计划

已确认 · [Spec](spec.md) · [Design](design.md) · [迭代流程](../../standards/workflow.md)

> 默认使用 `superpowers:executing-plans` 在当前会话逐项执行。用户选择分派时使用 `superpowers:subagent-driven-development`。完成一步勾选一步。

**目标**　用一个 PR 交付 ERC-20 转账和授权准备的模拟检查与白名单标记。

**架构**　RPC 保留合约回退证据。Service 校验模拟结果并判断收录状态。MCP 声明结果字段并返回脱敏提示。

**技术栈**　Go 1.25+、go-ethereum、官方 MCP Go SDK、Streamable HTTP。

## 任务与验收

| 顺序 | 交付 | 主要验证 |
|---|---|---|
| 1 | RPC 回退识别与共用模拟检查 | 正常返回、异常编码、合约回退和节点故障可区分 |
| 2 | 转账模拟 | 代币不足提前停止，模拟通过后才估费，钱包参数一致 |
| 3 | 授权模拟 | 设置、调整、撤销及归零提示，覆盖两家 DEX 的授权流程 |
| 4 | 白名单标记 | 两个工具均返回布尔值，核对网络、地址、Schema 和提示 |
| 5 | 集成验收与 PR | 对照 [Spec 的 9 项标准](spec.md#验收标准)分别记录模拟与实网证据 |

## 执行约束

- 遵守[安全红线](../../../AGENTS.md#安全红线)和[网络选择规则](../../architecture.md#网络选择)。仅在 `1030` 和 `71` 只读验证，不签名、不广播。金额使用最小单位和 `big.Int`。
- 任务 1–4 先运行新增测试，核实失败原因，再实现并复跑至通过。每项单独提交代码、测试和本页进度。保持[原有时限和错误脱敏](../008-transfer-approval-errors/design.md#错误如何传给-agent)。

## 开发清单

### 1. 区分模拟失败与无法核实

- [x] 在 `internal/infra/rpc/client_test.go` 将回退证据表覆盖到 `eth_call` 和 `eth_estimateGas`。对照错误码 3 搭配合法数据、`0x`、缺失或非法数据，以及其他错误码、超时和取消。断言错误文本不含节点原文。
- [x] 在 `internal/service/transaction_test.go` 覆盖标准布尔编码 1 和 0、非法值 2、空返回、短值、非十六进制和尾随字节。运行 `go test -count=1 ./internal/infra/rpc ./internal/service -run 'Client|SimulateERC20|ApprovalAdjustmentEvidence'`，确认现有客户端丢失模拟回退证据。
- [x] 修改 `internal/infra/rpc/client.go`，两种方法共用 `ethclient.RevertErrorData`。在 `internal/service/transaction.go` 复用 `decodeERC20Uint256`，保留 `*infrarpc.RevertError` 供调用方诊断。其他错误使用 `preparation_error.go` 的受控文案。
- [x] 在 `internal/service/approval.go` 的撤销探测中复用模拟检查，只有通过才建议可能需撤销。复跑并检查 `go test -count=1 ./internal/service -run 'Swap|PoS'`。提交 `fix: 区分 ERC-20 模拟结果与合约回退`。

<details><summary>共用检查与关键断言</summary>

```go
func simulateERC20(ctx context.Context, source infrarpc.Caller, chainID int, tx evmTransaction) error {
    var raw string
    if err := source.Call(ctx, chainID, "eth_call", &raw, tx, "latest"); err != nil {
        var revert *infrarpc.RevertError
        if errors.As(err, &revert) { return revert }
        return preparationError("Cannot complete the ERC-20 simulation. Please retry.")
    }
    value, err := decodeERC20Uint256(raw, "simulation result")
    if err != nil || value.BitLen() > 1 {
        return preparationError("Cannot verify the ERC-20 simulation result. Check the token contract.")
    }
    if value.Sign() == 0 {
        return preparationError("The token returned false during simulation. Check the transaction details.")
    }
    return nil
}

func TestSimulateERC20EmptyResult(t *testing.T) {
    s := &fakeTransferRPC{}
    setRPCResponse(t, s, "eth_call", "0x")
    err := simulateERC20(t.Context(), s, 71, evmTransaction{})
    if err == nil || !strings.Contains(PublicPreparationError(err).Error(), "Cannot verify") {
        t.Fatal(err)
    }
}
```

</details>

### 2. 转账通过模拟后再估费

- [ ] 修改 `internal/service/transfer_test.go` 和 `cmd/defi-mcp/transfer_approval_mcp_test.go`。按选择器区分余额与转账，记录两次 `eth_call` 的参数。即便模拟节点能估费，目标返回 `false`、空值、畸形数据、回退或超时也应在第 3 次调用后停止。
- [ ] 更新 `cmd/defi-mcp/approval_mcp_test.go` 中共用的 `mcpApprovalRPC`，按请求数据返回余额、额度或标准布尔值。运行 `go test -count=1 ./internal/service ./cmd/defi-mcp -run 'Transfer|Allowance'`，复现转账跳过模拟。
- [ ] 在 `internal/service/transfer.go` 的 `PrepareERC20Transfer` 中将已编码交易传给 `simulateERC20`。模拟或估费确认回退时提示合约拒绝，保留其他费用错误。核对[调用顺序](design.md#先模拟再估费)、原生 CFX 费用差额和钱包参数。
- [ ] 复跑，核对代币余额不足只调用 2 次，成功调用 6 次。CFX 指定金额和全部转出不变。提交 `feat: 在 ERC-20 转账估费前模拟目标交易`。

<details><summary>模拟节点返回失败的 MCP 测试</summary>

```go
func TestTransferRejectsFalseBeforeGas(t *testing.T) {
    session, count := preparationClient(t, map[string]any{
        "eth_getCode": "0x6000", "0x70a08231": fmt.Sprintf("0x%064x", 100),
        "0xa9059cbb": fmt.Sprintf("0x%064x", 0),
        "eth_estimateGas": "0x3", "eth_gasPrice": "0x2", "eth_getBalance": "0x8",
    })
    const name = "prepare_erc20_transfer"
    checkMCPError(t, t.Context(), session, name, transferArguments(name), "returned false")
    if count.Load() != 3 { t.Fatal(count.Load()) }
}
```

</details>

### 3. 授权模拟与撤销诊断

- [ ] 在 `internal/service/approval_test.go` 和 `cmd/defi-mcp/transfer_approval_mcp_test.go` 中按完整 calldata 或调用顺序区分目标授权与追加的撤销探测。覆盖首次设置、非零调整、同额设置、主动撤销。验证每种操作都模拟且不查代币余额。
- [ ] 逐类验证目标授权返回 `false`、空值、异常编码或超时时无钱包请求、无估费和撤销建议。分别在模拟和估算 Gas 阶段注入回退，覆盖明确要求归零、其他已知原因和原因不明的拒绝。对照成功响应的 `0x` 与回退数据的 `0x`，核对[追加调用条件及次数](design.md#非零授权调整)。
- [ ] 运行 `go test -count=1 ./internal/service ./cmd/defi-mcp -run 'Approval|Allowance|WallFreeX|Swap'`，确认原流程忽略目标授权的返回值。
- [ ] 修改 `internal/service/approval.go`，目标模拟和估费共用同一套回退判定。仅符合条件时调用 `adjustmentError`。探测失败不得递归探测。同步 `cmd/defi-mcp/swap_mcp_test.go` 的模拟节点，对 `approve` 返回标准 `true`，保持原额度直至测试显式切换状态。
- [ ] 复跑，逐字段比对模拟、估费与钱包请求的 `from`、`to`、`data`。检查零额度 ABI、错误脱敏、共享 25 秒时限，以及 Swappi 和 WallFreeX 授权后重新准备兑换。提交 `feat: 模拟 ERC-20 授权并复用撤销诊断`。

<details><summary>非零调整不因空返回触发撤销探测</summary>

```go
func TestApprovalEmptyResultStopsBeforeProbe(t *testing.T) {
    session, count := preparationClient(t, map[string]any{
        "eth_getCode": "0x6000", "0xdd62ed3e": fmt.Sprintf("0x%064x", 42),
        "0x095ea7b3": "0x",
    })
    const name = "prepare_erc20_approval"
    checkMCPError(t, t.Context(), session, name, transferArguments(name), "Cannot verify")
    if count.Load() != 3 { t.Fatal(count.Load()) }
}
```

</details>

### 4. 两个准备工具返回白名单标记

- [ ] 在 `internal/service/token_whitelist_test.go` 和 `cmd/defi-mcp/transfer_approval_mcp_test.go` 中使用两网已收录地址、大小写变体、同名不同地址和跨网地址。先检查 `isWhitelisted` 是否存在，再检查布尔值。对照 CFX 转账及授权查询，确认其 Schema 和结果均不含该字段。
- [ ] 运行 `go test -count=1 ./internal/service ./cmd/defi-mcp -run 'Whitelist|Transfer|Approval|Allowance'`，复现白名单外代币成功结果缺少标记。
- [ ] 修改 `internal/service/token_whitelist.go`、`transfer.go`、`approval.go`。复用 `ListWhitelistedTokens`，以校验过的网络和地址匹配。按[设计](design.md#白名单标记)返回 `ERC20TransferPreparation` 和 `ApprovalPreparation`，不额外调用 RPC。
- [ ] 修改 `internal/mcp/transfer.go`、`approval.go`，同步 ERC-20 转账处理函数的返回类型和错误零值。校验工具描述及字段说明包含核对网络、地址和收录不保证安全的提示。用 `schemaFromTool`、`callMCPTool` 检查必填类型及两种 JSON 输出。
- [ ] 复跑并执行 `go test -count=1 ./cmd/defi-mcp`。核对两网白名单外代币仍有钱包请求，失败时只有脱敏错误。提交 `feat: 返回 ERC-20 转账与授权的白名单标记`。

<details><summary>转账结果与未收录代币的断言</summary>

```go
type ERC20TransferPreparation struct {
    TransferPreparation
    IsWhitelisted bool `json:"isWhitelisted" jsonschema:"If false, verify the network and token contract. Listing does not guarantee safety."`
}

func TestTransferUnlistedWhitelistFlag(t *testing.T) {
    session, _ := preparationClient(t, map[string]any{
        "eth_getCode": "0x6000", "0x70a08231": fmt.Sprintf("0x%064x", 100),
        "0xa9059cbb": fmt.Sprintf("0x%064x", 1),
        "eth_estimateGas": "0x3", "eth_gasPrice": "0x2", "eth_getBalance": "0x8",
    })
    const name = "prepare_erc20_transfer"
    args := transferArguments(name)
    args["token"] = "0x3333333333333333333333333333333333333333"
    got := callMCPTool(t, t.Context(), session, name, args)
    if got["isWhitelisted"] != false || got["walletRequest"] == nil { t.Fatal(got) }
}
```

</details>

### 5. 两网只读验收与 PR

- [ ] 扩展 `cmd/defi-mcp/transfer_approval_integration_test.go`。通过 `bothNetworks`、`readOnlyRPC` 和标准 MCP 客户端核实链 ID、区块、USDT 合约及公开账户余额。各网准备转账、非零授权和零额度授权，记录已有额度。余额允许时转账预览取 1 个最小单位，零余额时用 0 并注明边界。
- [ ] 用独立的 `eth_call` 对照钱包请求，核对发起人、合约、收款人或被授权方、金额和标准返回值。确认 `isWhitelisted` 为真，保留原有余额及费用差额测试。运行 `go test -tags=integration -count=1 -v ./cmd/defi-mcp -run TestTransferApprovalReadOnlyIntegration`，检查两个网络均执行。
- [ ] 从仓库根目录执行[本地 CI](../../../.github/workflows/ci.yml)和完整集成测试。格式、模块和差异检查应无输出。逐项核对跳过原因，提交 `test: 核验两网 ERC-20 模拟与钱包请求一致性`。

```sh
gofmt -l .
go mod tidy -diff
go vet -tags=integration ./...
go test -race -count=1 ./...
go build ./...
go test -tags=integration -count=1 -v ./...
git diff --check
```

- [ ] 自审并完成独立评审，修复后复验。向 `main` 提交一个草稿 PR，按[验收记录](../../standards/workflow.md#验收记录)列出版本、命令、网络、区块和逐项结果。白名单外代币、非零调整、强制归零或异常返回如仅有模拟样本，逐项标明实网未验证。设计调研不计入验收。
- [ ] 用户批准 PR 和验收结果且满足[合并门禁](../../standards/workflow.md#合并门禁)后 squash 合并，核对 `main` 提交标题中的真实 PR 编号与链接，再同步和清理分支。
