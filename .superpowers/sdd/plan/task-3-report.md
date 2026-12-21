# Task 3 实施报告

## 状态

已完成 ERC-20 授权 MCP 工具注册、调用转换、Handler 组装、入口注入和错误脱敏。实现提交标题为 `feat: expose ERC-20 approval tools`。

## 交付内容

- 新增 `get_erc20_allowance`。
  - 必填 `chainId`、`owner`、`token`、`spender`。
  - `chainId` Schema 枚举为 `1030` 和 `71`。
  - 地址在 MCP 层转换为 `common.Address`，调用 `ApprovalService.GetERC20Allowance`。
  - 标记为 `ReadOnlyHint`，输出使用 SDK 生成的 `outputSchema`、文本 JSON 和 `structuredContent`。
- 新增 `prepare_erc20_approval`。
  - 额外要求十进制非负整数 `amount`。
  - 复用现有整数解析逻辑，拒绝空字符串、`all`、`unlimited`、小数和负数。
  - 调用 `ApprovalService.PrepareERC20Approval`，金额 `0` 由 Service 编码为标准 `approve(spender, 0)`。
  - 标记为 `ReadOnlyHint`，明确服务不签名和广播。
- 新增 `NewHandlerWithTransferAndApproval`，`NewHandlerWithTransfer` 继续传入 nil approval service，保持已有调用方兼容。
- 程序入口创建 `ApprovalService` 并注入新的 Handler 入口。
- 转账错误中间件扩展到转账和授权工具，所有工具执行错误返回短提示并移除内部错误、RPC 内容和结构化钱包请求。未知工具仍由 MCP 协议处理。
- 新增 Streamable HTTP 测试，覆盖发现、Schema 必填字段、allowance 查询、零额度授权准备、文本与结构化输出一致性、非法金额脱敏和原有转账错误脱敏。

## 验证

- `go test ./cmd/defi-mcp -run 'TestApprovalTools|TestGetERC20Allowance|TestPrepareERC20Approval' -count=1`
- `go test ./cmd/defi-mcp ./internal/mcp -count=1`
- `go test ./...`
- `go vet ./...`
- `git diff --check`

上述命令均通过。测试使用 fake RPC 和 Streamable HTTP，没有签名、广播或真实网络写入。

## 未验证项

- 未执行两网真实 RPC 只读核验，该核验属于后续集成任务。
- 工作区中已有的 `docs/iterations/README.md`、`docs/iterations/004-erc20-approvals/plan.md` 和其他 `.superpowers` 文件未由本任务修改或提交。
