# 008 · 转账与授权失败提示实施计划

已确认 · [Spec](spec.md) · [Design](design.md) · [迭代流程](../../standards/workflow.md)

> 默认使用 `superpowers:executing-plans` 在当前会话逐项执行。若用户选择分派任务，改用 `superpowers:subagent-driven-development`。完成一步勾选一步。

**目标**　一个 PR 交付四个现有工具的失败提示，保留入参、成功结果及原有钱包请求格式。

**架构**　RPC 识别合约回退，Service 计算差额并判断授权失败原因，MCP 仅输出可公开的短文本。

**技术栈**　Go 1.25+、go-ethereum、官方 MCP Go SDK、Streamable HTTP。

## 任务与验收

| 顺序 | 交付 | 对应 [Spec](spec.md#验收标准) | 主要证据 |
|---|---|---|---|
| 1 | RPC 与估费错误分类 | 授权调整、其他错误 | 回退数据、超时、畸形响应可区分，兑换和质押回归通过 |
| 2 | 余额、费用与合约检查 | 余额和费用 5 项 | 差额、单位、调用顺序、全部转出边界 |
| 3 | 非零授权调整 | 授权调整 3 项 | 回退证据、模拟返回值、额外调用次数 |
| 4 | 四个工具的 MCP 输出 | 其他错误与兼容性 2 项、全部失败场景 | 标准客户端核对脱敏、字段提示、成功结果 |
| 5 | 两网验证和 PR | 全部 10 项 | 模拟和实网分别记录，标明未验证项 |

## 执行约束

- 遵守[安全红线](../../../AGENTS.md#安全红线)和[网络选择规则](../../architecture.md#网络选择)。只读访问 `1030` 和 `71`，不签名、不广播。金额按最小单位用 `big.Int` 运算。
- 任务 1–4 先写测试并运行，核实失败原因再实现，复跑同一命令至通过。每项单独提交代码、测试和本页进度。文件名沿用各任务所列目录。

## 开发清单

### 1. 区分合约回退和估费故障

- [x] 扩展 `internal/infra/rpc/client_test.go` 和 `internal/service/transaction_test.go`。用 `newTestRPCServer` 对照错误码 3 搭配 `0x`、合法数据、缺失数据和非法十六进制。另测相同消息的其他错误码、取消、超时、异常 Gas 和 Gas 价格。
- [x] 运行 `go test -count=1 ./internal/infra/rpc ./internal/service -run 'Client|EstimateFee'`，复现回退证据被丢弃。
- [x] 修改 `internal/infra/rpc/client.go` 和 `internal/service/transaction.go`。按[设计](design.md#错误如何传给-agent)保留回退数据，错误链不包含原始 RPC 错误。保留 `estimateFee` 签名和估费失败标识。
- [x] 复跑并执行 `go test -count=1 ./internal/service -run 'Swap|PoS'`。提交 `fix: 区分估费时的合约回退与节点故障`。

<details><summary>错误类型和关键断言</summary>

```go
// internal/infra/rpc
type RevertError struct{ Data []byte }
func (e *RevertError) Error() string { return "contract reverted" }

// internal/service/transaction_test.go
func TestEstimateFeePreservesRevert(t *testing.T) {
    source := &fakeTransferRPC{methodErrors: map[string]error{
        "eth_estimateGas": &infrarpc.RevertError{Data: []byte{1, 2, 3, 4}},
    }}
    _, _, _, err := estimateFee(t.Context(), source, 1030, evmTransaction{})
    var r *infrarpc.RevertError
    if !errors.Is(err, errCannotEstimateGas) || !errors.As(err, &r) || !bytes.Equal(r.Data, []byte{1, 2, 3, 4}) {
        t.Fatal(err)
    }
}
```

</details>

### 2. 计算转账和授权差额

- [x] 在 `internal/service/transfer_test.go`、`approval_test.go`、`transaction_test.go` 补表驱动测试。模拟 Gas 为 3、价格为 2，预留 8 Drip。核对指定转出 100 时余额 90、105、108 分别为本金差 10、费用差 3、成功。全部转出覆盖首次、重估、最终复核的余额小于或等于预留费。
- [x] 覆盖 ERC-20 代币不足、代币足够但 CFX 不足、三类授权费用不足及零代币余额。按 ABI 选择器断言授权不查 `balanceOf`，代币不足时不估费。区分无代码、读取失败和无效编码，覆盖超过 64 位的金额。
- [x] 运行 `go test -count=1 ./internal/service -run 'Transfer|Approval|Allowance|NativeBalance|EstimateFee'`，确认缺少差额且本金不足仍在估费。
- [x] 修改同目录 `transfer.go`、`approval.go`、`transaction.go`，按[检查顺序](design.md#余额检查顺序)共用合约检查与费用差额计算。保留两个 CFX 公开方法。新增 `preparation_error.go`，仅用受控字段生成可公开错误。
- [x] 更新旧的余额不足断言，复跑并核对成功交易的金额、ABI 和钱包参数不变。提交 `fix: 提示转账本金和预留网络费的准确差额`。

<details><summary>差额、公开错误和提前返回测试</summary>

```go
// internal/service/preparation_error.go
type preparationError string
func (e preparationError) Error() string { return string(e) }
func PublicPreparationError(err error) error {
    if err == nil { return nil }
    var safe preparationError
    if errors.As(err, &safe) { return safe }
    return errors.New("Cannot complete this request. Please retry.")
}
func feeShortfall(fee, available *big.Int) error {
    if available.Cmp(fee) >= 0 { return nil }
    gap := new(big.Int).Sub(fee, available)
    return preparationError(fmt.Sprintf("Insufficient CFX for the network fee, short by %s Drip.", gap))
}

// internal/service/transfer_test.go
func TestTransferPrincipalStopsBeforeGas(t *testing.T) {
    s := &fakeTransferRPC{balance: "0x5a"}
    _, from, _, to := approvalFixture()
    out, err := NewTransferService(s).PrepareCFXTransfer(t.Context(), 1030, from, to, big.NewInt(100))
    if err == nil || !strings.Contains(err.Error(), "10 Drip") || strings.Join(s.calls, ",") != "eth_getBalance" || len(out.WalletRequest.Params) != 0 {
        t.Fatal(err, s.calls)
    }
}
```

</details>

### 3. 核实撤销建议的依据

- [x] 修改 `internal/service/approval_test.go`。替换将普通错误和畸形 Gas 判为必须撤销的旧断言。让 `fakeApprovalRPC` 按 ABI 方法区分 `allowance` 与 `approve`。模拟明确归零原因、近似文本、其他已知原因、Panic、无原因回退和异常数据，记录调用顺序。
- [x] 运行 `go test -count=1 ./internal/service -run 'Approval|Allowance'`，复现错误的二次估费。断言首次授权、同额设置、撤销、超时及异常 Gas 均不模拟撤销。
- [x] 修改 `internal/service/approval.go`，按[授权判定表](design.md#非零授权调整)使用任务 1 的回退类型和任务 2 的公开错误。精确匹配归零原因，明确标注模拟样本。只有原因不明的合约拒绝才追加一次 `eth_call`，解码检查同一 owner、token、spender 和零金额。
- [x] 复跑，核对明确归零时提示先撤销并确认额度为零。原因不明且模拟返回 `true` 时提示“可能”并建议核实规则，`false`、空返回、短值、尾随字节、回退和超时均建议重试。提交 `fix: 按合约回退和只读模拟区分授权失败原因`。

<details><summary>严格校验模拟返回值</summary>

```go
// internal/service/approval.go
func approvalProbeSucceeded(raw string) bool {
    value, err := decodeERC20Uint256(raw, "approval result")
    return err == nil && value.Cmp(big.NewInt(1)) == 0
}

func TestApprovalProbeSucceeded(t *testing.T) {
    one := common.BigToHash(big.NewInt(1)).Hex()
    for raw, want := range map[string]bool{
        one: true, (common.Hash{}).Hex(): false, "0x": false, "0x01": false,
        one + "00": false, common.BigToHash(big.NewInt(2)).Hex(): false,
    } {
        if approvalProbeSucceeded(raw) != want { t.Fatal(raw) }
    }
}
```

</details>

### 4. 通过标准 MCP 客户端核对提示

- [x] 在 `cmd/defi-mcp/transfer_mcp_test.go` 和 `approval_mcp_test.go` 替换旧通用提示断言。复用 `servicesMCPClient`、`checkMCPError`，逐项覆盖前述失败路径。用 `sensitive` 标记未知键、输入值、RPC 消息和回退原文，验证均不回显。
- [x] 用 `httptest.NewServer` 模拟 JSON-RPC 节点，接入生产用的 `infrarpc.NewClient`。从 MCP 入口验证错误码 3 与普通节点故障产生不同提示，检查额外调用次数，避免模拟直接返回 Service 已分类的错误。
- [x] 运行 `go test -count=1 ./cmd/defi-mcp -run 'Transfer|Approval|Allowance'`，确认当前中间件隐藏了具体原因。缺参、错类型、不支持的网络、零地址和非法金额均须在 RPC 前失败。
- [x] 修改 `internal/mcp/transfer.go`、`approval.go`、`server.go`，移除 `transferErrors` 及注册。SDK 校验失败按声明的字段和格式提示，四个工具的业务结果经 `PublicPreparationError` 和 `serviceResult` 返回。未知错误只提供安全重试提示。
- [x] 复跑并执行 `go test -count=1 ./cmd/defi-mcp`。对照[工具规范](../../standards/mcp-tool-spec.md#验收)核对发现结果、只读标记、成功 JSON 一致性及失败无钱包请求。提交 `fix: 通过 MCP 返回脱敏的转账与授权失败提示`。

<details><summary>工具结果与标准客户端测试</summary>

```go
// internal/mcp
func preparationResult[T any](out T, err error) (*mcp.CallToolResult, T, error) {
    return serviceResult(out, service.PublicPreparationError(err))
}

// cmd/defi-mcp/approval_mcp_test.go
func TestApprovalInvalidSpenderHint(t *testing.T) {
    session, ctx, cleanup := approvalMCPClient(t)
    defer cleanup()
    checkMCPError(t, ctx, session, "get_erc20_allowance", map[string]any{
        "chainId": 1030, "owner": swapOwner, "token": swapUSDT, "spender": "sensitive",
    }, "spender")
}
```

</details>

### 5. 两网只读验收与 PR

- [x] 新增 `cmd/defi-mcp/transfer_approval_integration_test.go`，使用 `integration` 标签，复用 `bothNetworks`、`readOnlyRPC` 和标准 MCP 客户端。核实链 ID、区块和合约代码。分别从链上 CFX 与代币余额加 10 构造不足样本，核对差额与单位。用无代码地址验证合约检查，查询真实额度并只读准备零额度授权。余额变化时重新取样。
- [x] 从仓库根目录执行[本地 CI](../../../.github/workflows/ci.yml)和集成测试。格式、模块和差异检查应无输出，其他命令应通过。逐条检查跳过原因。

```sh
gofmt -l .
go mod tidy -diff
go vet -tags=integration ./...
go test -race -count=1 ./...
go build ./...
go test -tags=integration -count=1 -v ./...
git diff --check
```

- [x] 提交 `test: 覆盖两网转账与授权失败提示的只读验收`。自审分支，向 `main` 创建一个草稿 PR。按[验收记录](../../standards/workflow.md#验收记录)列出 10 项结果、版本、命令、网络和证据。无真实样本的强制归零仅记模拟结果，设计调研不计入本轮验收。
- [x] 完成独立评审、修复和复验，补测[工具超时与参数校验](design.md#错误如何传给-agent)。实网费用读数变化时重新取样。
- [ ] 用户批准 [PR #17](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/17) 与验收结果且满足[合并门禁](../../standards/workflow.md#合并门禁)后 squash 合并，核对 `main` 提交标题末尾的真实 PR 编号和链接，再清理分支。
