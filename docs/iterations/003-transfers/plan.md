# 003 · CFX、ERC-20 转账及转账结果核验计划

已完成 · 2026-12-21 · [Spec](spec.md) · [Design](design.md) · [工程流程](../../standards/workflow.md)

## 交付方式

一个功能分支和一个 PR。代码任务按顺序提交，每项任务包含对应测试。全程只读 RPC，不签名、不广播、不发送资产。

## 任务顺序

| 顺序 | 任务 | 主要内容 | 验证 |
|---|---|---|---|
| 1 | 配置和 RPC 基础层 | 增加两网 RPC URL 配置，校验 URL，按 chainId 路由客户端，封装 JSON-RPC 超时、错误和响应校验 | 配置覆盖、两网隔离、HTTP 错误、超时和空结果测试 |
| 2 | CFX 明确金额 | 实现地址和金额校验、余额与费用预检查、`eth_sendTransaction` 钱包请求 | 正常、零地址、负数、余额不足、gas 估算失败和请求字段测试 |
| 3 | ERC-20 转账 | 实现合约代码检查、`balanceOf`、标准 `transfer` ABI 编码、原生 CFX 费用检查 | ABI 参数、代币余额不足、合约不存在、回退和白名单外合约测试 |
| 4 | CFX 全部转出 | 实现余额扣费、gas 和 gas price 估算、`120/100` 整数余量、最多三次重估，并调用明确金额流程 | 余额不足、候选金额为零、估算变化、整数边界和最终金额测试 |
| 5 | 交易状态查询 | 实现 `not_found`、`pending`、`executed`、`failed`，确认数以及 safe/finalized 状态 | 交易缺失、收据缺失、成功、失败、确认数和安全区块不可用测试 |
| 6 | MCP 工具接入 | 注册 `prepare_cfx_transfer`、`prepare_erc20_transfer`、`get_transaction_status`，定义 Schema、结构化响应和脱敏错误 | 工具发现、必填参数、只读声明、响应 Schema 和错误内容测试 |
| 7 | 组装和文档 | 接入 `main.go`，更新 README、环境变量示例和架构说明 | 默认配置、启动、健康检查、已有资产工具回归 |
| 8 | 验收与自审 | 按 Spec 验收矩阵记录模拟测试和真实只读验证，检查安全红线和文档链接 | `gofmt`、`go vet`、`go test -race -count=1 ./...`、`go build ./...`，两网 RPC 只读验证 |

## 任务边界

- Service 使用直接参数。`PrepareCFXTransferAll` 计算具体金额后调用 `PrepareCFXTransfer`。
- RPC 层只提供读取和估算方法，不提供发送交易的方法。
- MCP 层不直接拼装业务 calldata，ERC-20 ABI 编码集中在 Service 辅助代码。
- 不增加钱包连接、账户选择、签名或广播能力。
- 真实网络验证只查询余额、估算 gas、读取交易和区块状态，不使用任何写链方法。

## 验收记录

任务 1 至 8 已完成，[PR #10](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/10) 经用户评审后合并。模拟测试、真实 RPC 只读验证和未验证项见 [Spec 验收记录](spec.md#验收记录)。
