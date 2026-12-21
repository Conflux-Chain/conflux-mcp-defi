# 004 · ERC-20 授权管理实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** 为 Conflux eSpace 主网和测试网提供 ERC-20 allowance 查询与标准授权交易准备能力，支持设置、调整和撤销授权。

**Architecture:** 在 Service 层新增独立的 `ApprovalService`，通过只读 RPC 读取 allowance、估算标准 `approve` 交易并生成钱包请求。将原 TransferService 的原生余额和交易费用估算抽取为共享辅助函数，MCP 层新增两个只读工具并保持现有转账入口兼容。

**Tech Stack:** Go 1.25+、官方 MCP Go SDK、go-ethereum ABI/RPC、`math/big` 整数运算、Streamable HTTP。

**Spec:** `docs/iterations/004-erc20-approvals/spec.md`  
**Design:** `docs/iterations/004-erc20-approvals/design.md`

## Global Constraints

- 仅接受 Conflux eSpace `chainId` `1030` 和 `71`，禁止默认网络、跨网回退和自动切换。
- 金额使用最小单位的整数和十进制文本传输，禁止浮点运算。
- 服务只读取链上数据并生成钱包交易请求，不接收私钥或助记词，不签名，不广播。
- 授权交易只能是标准 ERC-20 `approve(spender,uint256)`，禁止任意 calldata、批量交易、Permit 和 `increaseAllowance`/`decreaseAllowance`。
- Token 余额不足不影响授权查询和准备，只检查支付网络费所需的 CFX 余额。
- MCP 工具声明 `outputSchema`，`structuredContent` 与文本 JSON 保持一致，执行失败返回 `isError: true`。
- 提交 PR 时保留 GitHub 默认 squash 标题，或在自定义标题中保留 `(#PR)`。

---

### Task 1: 抽取共享交易准备辅助函数

**Files:**
- Create: `internal/service/transaction.go`
- Modify: `internal/service/transfer.go`
- Test: `internal/service/transaction_test.go`
- Test: `internal/service/transfer_test.go`

**Interfaces:**
- Consumes: 现有 `infrarpc.Caller`、`evmTransaction`、`parseQuantity` 和 `TransferFeeEstimate` 的行为。
- Produces: `estimateFee(ctx, source, chainID, transaction)` 与 `nativeBalance(ctx, source, chainID, owner)`，供 TransferService 和 ApprovalService 共用。

- [x] **Step 1: 写共享估算行为的失败测试**

在 `transaction_test.go` 增加表驱动测试，固定以下输入和预期。

```go
func TestEstimateFeeUsesIntegerSafetyMargin(t *testing.T) {
    // eth_estimateGas = 0x5208, eth_gasPrice = 0x2
    // expected reservedFee = ceil(21000 * 2 * 120 / 100)
}

func TestNativeBalanceRejectsInvalidQuantity(t *testing.T) {
    // eth_getBalance returns "0x" and the helper returns a sanitized error.
}
```

- [x] **Step 2: 运行测试确认当前实现尚未满足共享接口**

Run: `go test ./internal/service -run 'TestEstimateFeeUsesIntegerSafetyMargin|TestNativeBalanceRejectsInvalidQuantity' -count=1`  
Expected: FAIL because the shared helper file and functions do not exist.

- [x] **Step 3: 移动共享逻辑并保持转账行为不变**

将 `evmTransaction`、数量解析、原生余额读取和 gas/gas price/预留费用计算放入 `transaction.go`，使用以下签名。

```go
func estimateFee(
    ctx context.Context,
    source infrarpc.Caller,
    chainID int,
    transaction evmTransaction,
) (gas, gasPrice, reservedFee *big.Int, err error)

func nativeBalance(
    ctx context.Context,
    source infrarpc.Caller,
    chainID int,
    owner common.Address,
) (*big.Int, error)
```

修改 `transfer.go` 让 `PrepareCFXTransfer`、`PrepareCFXTransferAll` 和 `PrepareERC20Transfer` 调用共享函数，保留现有错误语义和 JSON 输出。

- [x] **Step 4: 运行共享与既有转账测试**

Run: `go test ./internal/service -run 'TestEstimateFee|TestNativeBalance|TestPrepareCFXTransfer|TestPrepareERC20Transfer' -count=1`  
Expected: PASS，转账测试输出与重构前一致。

- [x] **Step 5: 提交共享辅助重构**

```bash
git add internal/service/transaction.go internal/service/transaction_test.go internal/service/transfer.go internal/service/transfer_test.go
git commit -m "refactor: share transaction preparation helpers"
```

### Task 2: 实现 ApprovalService 和 ERC-20 ABI

**Files:**
- Create: `internal/service/approval.go`
- Create: `internal/service/approval_test.go`
- Modify: `internal/service/transfer.go`

**Interfaces:**
- Consumes: Task 1 的 `estimateFee`、`nativeBalance`、`parseQuantity` 和 `WalletRequest`。
- Produces: `NewApprovalService`, `GetERC20Allowance`, `PrepareERC20Approval`, `ERC20Allowance` 和 `ApprovalPreparation`。

- [x] **Step 1: 写 allowance 查询和准备的失败测试**

在 `approval_test.go` 使用专用 fake RPC，按方法和参数返回 JSON-RPC 结果。至少覆盖以下测试名称。

```go
func TestGetERC20AllowanceReadsAllowance(t *testing.T) {}
func TestPrepareERC20ApprovalBuildsApproveRequest(t *testing.T) {}
func TestPrepareERC20ApprovalAllowsZeroWithoutTokenBalance(t *testing.T) {}
func TestPrepareERC20ApprovalRejectsInsufficientNativeBalance(t *testing.T) {}
func TestPrepareERC20ApprovalReportsResetRequired(t *testing.T) {}
func TestApprovalRejectsZeroAddressesAndNegativeAmount(t *testing.T) {}
```

测试应断言 `eth_getCode`、`eth_call`、`eth_estimateGas`、`eth_gasPrice` 和 `eth_getBalance` 的调用顺序，以及钱包请求只包含 `from`、Token 合约 `to` 和 ABI `data`。

- [x] **Step 2: 运行测试确认 Service 尚未实现**

Run: `go test ./internal/service -run 'TestGetERC20Allowance|TestPrepareERC20Approval|TestApprovalRejects' -count=1`  
Expected: FAIL because `ApprovalService` 和授权结果类型尚未定义。

- [x] **Step 3: 扩展共享 ERC-20 ABI**

在现有 ABI 中加入 `allowance(address,address)` 和 `approve(address,uint256)`，并提供包内辅助函数。

```go
func encodeERC20Allowance(owner, spender common.Address) (string, error)
func encodeERC20Approve(spender common.Address, amount *big.Int) (string, error)
```

保留已有 `balanceOf` 和 `transfer` 编码结果，增加 ABI 编码测试，确认 `approve` selector 为标准 `0x095ea7b3`。

- [x] **Step 4: 实现查询接口**

实现以下类型和方法，所有金额输出十进制字符串。

```go
type ERC20Allowance struct {
    ChainID  int    `json:"chainId"`
    Owner    string `json:"owner"`
    Token    string `json:"token"`
    Spender  string `json:"spender"`
    Allowance string `json:"allowance"`
    QueriedAt string `json:"queriedAt"`
}

func (s *ApprovalService) GetERC20Allowance(
    ctx context.Context,
    chainID int,
    owner, token, spender common.Address,
) (ERC20Allowance, error)
```

先校验网络和非零地址，再读取 Token code 和 allowance。RPC 错误、空 code 或无效返回值均返回脱敏错误。

- [x] **Step 5: 实现授权准备接口**

实现以下方法，先读取当前 allowance，再构造和估算标准 `approve`。

```go
func (s *ApprovalService) PrepareERC20Approval(
    ctx context.Context,
    chainID int,
    owner, token, spender common.Address,
    targetAllowance *big.Int,
) (ApprovalPreparation, error)
```

`ApprovalPreparation` 至少包含 `chainId`、`owner`、`token`、`spender`、`currentAllowance`、`targetAllowance`、`feeEstimate`、`walletRequest` 和 `queriedAt`。调用共享 `estimateFee` 和 `nativeBalance`，不读取 Token 余额。

- [x] **Step 6: 实现零额度前置探测**

当当前额度和目标额度均非零且目标 `eth_estimateGas` 失败时，再估算 `approve(spender, 0)`。零额度估算成功时返回固定的脱敏错误 `allowance must be reset to zero before setting a new non-zero amount`，两次估算都失败时返回通用的交易估算错误。任何失败路径都不返回钱包请求。

- [x] **Step 7: 运行 Service 测试并提交**

Run: `go test ./internal/service -run 'Test(GetERC20Allowance|PrepareERC20Approval|Approval)' -count=1`  
Expected: PASS，覆盖查询、目标额度、撤销、费用不足、非法地址和 zero-first 错误。

```bash
git add internal/service/approval.go internal/service/approval_test.go internal/service/transfer.go
git commit -m "feat: add ERC-20 approval service"
```

### Task 3: 注册 MCP 授权工具并接入 Handler

**Files:**
- Create: `internal/mcp/approval.go`
- Create: `cmd/defi-mcp/approval_mcp_test.go`
- Modify: `internal/mcp/server.go`
- Modify: `internal/mcp/transfer.go`
- Modify: `cmd/defi-mcp/main.go`
- Modify: `cmd/defi-mcp/transfer_mcp_test.go`

**Interfaces:**
- Consumes: Task 2 的 `ApprovalService`、`ERC20Allowance` 和 `ApprovalPreparation`。
- Produces: `get_erc20_allowance` 与 `prepare_erc20_approval`，并让程序入口实际注入 `ApprovalService`。

- [x] **Step 1: 写 MCP 发现和调用的失败测试**

在 `approval_mcp_test.go` 使用 fake RPC 和 Streamable HTTP，验证工具名、只读声明、Schema 必填字段和关键输出。

```go
func TestApprovalToolsAreDiscoverable(t *testing.T) {}
func TestGetERC20AllowanceOverStreamableHTTP(t *testing.T) {}
func TestPrepareERC20ApprovalOverStreamableHTTP(t *testing.T) {}
func TestPrepareERC20ApprovalRejectsInvalidAmount(t *testing.T) {}
```

断言 `prepare_erc20_approval` 的 `amount: "0"` 生成 `approve` ABI 数据，且文本 JSON 与 `structuredContent` 一致。

- [x] **Step 2: 运行 MCP 测试确认工具尚未注册**

Run: `go test ./cmd/defi-mcp -run 'TestApprovalTools|TestGetERC20Allowance|TestPrepareERC20Approval' -count=1`  
Expected: FAIL because the new tools are not present in the handler.

- [x] **Step 3: 实现工具 Schema 和调用转换**

在 `approval.go` 定义两个输入类型。

```go
type erc20AllowanceInput struct {
    ChainID int    `json:"chainId"`
    Owner   string `json:"owner"`
    Token   string `json:"token"`
    Spender string `json:"spender"`
}

type erc20ApprovalInput struct {
    ChainID int    `json:"chainId"`
    Owner   string `json:"owner"`
    Token   string `json:"token"`
    Spender string `json:"spender"`
    Amount  string `json:"amount"`
}
```

为 `chainId` 设置枚举 `[1030, 71]`。MCP 层把地址转换为 `common.Address`，使用现有十进制整数解析逻辑，拒绝 `all`、`unlimited`、小数、负数和空字符串。

- [x] **Step 4: 接入 Handler 和程序入口**

新增 `NewHandlerWithTransferAndApproval(assetService, transferService, approvalService)`，保留 `NewHandlerWithTransfer` 并让它调用新入口时传入 nil approval service。`registerTools` 仅在 ApprovalService 非 nil 时注册授权工具。`cmd/defi-mcp/main.go` 创建 `service.NewApprovalService(rpcClient)` 并注入新入口。

- [x] **Step 5: 统一授权工具错误脱敏**

将现有转账错误中间件扩展为覆盖四个准备/查询工具，确保参数或 RPC 错误时返回简短建议，不输出内部错误、RPC 响应和钱包交易请求。未知工具仍保留协议错误。

- [x] **Step 6: 运行 MCP 测试并提交**

Run: `go test ./cmd/defi-mcp ./internal/mcp -count=1`  
Expected: PASS，既有资产和转账工具测试不回归，新增授权工具均可发现和调用。

```bash
git add internal/mcp/approval.go internal/mcp/server.go internal/mcp/transfer.go cmd/defi-mcp/main.go cmd/defi-mcp/approval_mcp_test.go cmd/defi-mcp/transfer_mcp_test.go
git commit -m "feat: expose ERC-20 approval tools"
```

### Task 4: 补充集成核验和文档

**Files:**
- Modify: `docs/iterations/004-erc20-approvals/design.md`
- Modify: `docs/iterations/004-erc20-approvals/spec.md`
- Modify: `README.md`
- Test: `internal/service/approval_integration_test.go`

**Interfaces:**
- Consumes: 已实现的两个授权工具和两网 RPC 配置。
- Produces: 可复现的只读集成核验记录和用户可见的工具使用说明。

- [x] **Step 1: 增加默认禁用的两网只读集成测试**

复用现有 integration build tag 和环境变量，查询主网、测试网的 allowance，并完成授权交易 gas 估算。测试只调用 `eth_getCode`、`eth_call`、`eth_estimateGas`、`eth_gasPrice` 和 `eth_getBalance`，不得调用签名或广播方法。

- [x] **Step 2: 运行模拟和集成测试**

Run: `go test -race -count=1 ./...`  
Expected: PASS，覆盖所有默认测试和数据竞争检测。

Run: `go test -tags=integration -count=1 -v ./...`  
Expected: 在配置两网 RPC 时完成只读核验，未配置时按现有集成测试约定跳过或返回明确配置提示。

- [x] **Step 3: 更新用户文档和验收记录**

在 `README.md` 增加两个工具的调用示例，说明 `amount: "0"` 表示撤销授权，明确服务不签名、不广播。根据实际测试结果在 Spec 的验收记录中逐项记录通过、失败或未验证，不把模拟测试写成真实网络验证。

- [x] **Step 4: 运行完整质量门禁并提交文档**

Run: `go test -race -count=1 ./...`  
Run: `go vet -tags=integration ./...`  
Run: `go build ./...`  
Run: `go mod tidy -diff`  
Expected: 全部通过，`go mod tidy -diff` 无输出。

```bash
git add README.md docs/iterations/004-erc20-approvals/spec.md docs/iterations/004-erc20-approvals/design.md internal/service/approval_integration_test.go
git commit -m "docs: record iteration 004 approval verification"
```

### Task 5: 自审、提交 PR 和验收

**Files:**
- Review: `docs/iterations/004-erc20-approvals/spec.md`
- Review: `docs/iterations/004-erc20-approvals/design.md`
- Review: `docs/iterations/004-erc20-approvals/plan.md`
- Review: all files changed by Tasks 1–4

**Interfaces:**
- Consumes: Tasks 1–4 的代码、测试、文档和 CI 结果。
- Produces: 用户可评审的功能分支和 PR，以及逐项验收证据。

- [ ] **Step 1: 对照 Spec 做自审**

逐项检查查询、设置、调整、撤销、余额规则、zero-first 错误、MCP Schema、错误脱敏和安全红线。确认代码中没有私钥、助记词、签名、广播或任意 calldata 入口。

- [ ] **Step 2: 检查提交和工作区**

Run: `git diff --check`  
Run: `git status --short --branch`  
Expected: 无空白错误，除功能分支外没有未预期文件。

- [ ] **Step 3: 创建 PR**

PR 标题使用 `feat: add ERC-20 approval management`。合并时保留 GitHub 默认的 squash 标题，或在自定义 squash 标题中加入 GitHub 分配的实际 PR 编号，确保最终 `main` 提交带有 `(#PR)`。

- [ ] **Step 4: 用户评审和验收**

提供 PR 链接、CI 链接、模拟测试结果、真实只读核验结果和未验证项。用户批准 PR 和验收结果后才合并，合并后确认 `main` 的最终提交标题包含对应的 `(#PR)`。

