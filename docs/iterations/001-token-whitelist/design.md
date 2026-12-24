# 001 · Token 白名单查询设计

已确认 · 2026-12-17 · [Spec](spec.md) · [技术架构](../../architecture.md)

## 模块职责

| 目录 | 本轮职责 |
|---|---|
| `cmd/defi-mcp/` | 加载配置，启动服务 |
| `internal/mcp/` | 初始化 MCP 服务，注册工具，适配协议 |
| `internal/service/` | 校验网络，维护并返回对应白名单 |

## 白名单数据结构

在 `internal/service/` 的独立 Go 文件中，主网和测试网各维护一份 `[]Token`，随服务编译发布。查询按配置顺序返回完整清单，保留同名、同符号的不同合约，无需建立索引。

MCP 输出直接复用 Service 层的 `Token` 结构体，通过 JSON 标签映射[代币字段](spec.md#代币字段)。`Decimals` 使用 `uint8`，`Description` 使用 `string`，通过 `omitempty` 省略空值。Service 层不依赖 MCP SDK。

## 配置管理

遵循 [Go 服务配置管理](../../standards/go-configuration.md)。本轮仅开放监听地址 `DEFI_MCP_ADDR`，当前默认值见 [.env.example](../../../.env.example)。

## HTTP 服务

采用 Go 标准库 `net/http`。用 `http.ServeMux` 在同一端口挂载官方 Go SDK 的无状态 Streamable HTTP 处理器（`/mcp`）和 `GET /health`，后续可扩展 REST 路由。

健康检查仅确认服务存活，正常时返回 HTTP 200 和纯文本 `OK`，不检查外部依赖，不暴露内部信息，也不注册为 MCP 工具。本轮不提供就绪检查或 `/api` 路由。

收到终止信号后调用 `http.Server.Shutdown`，停止接收新请求，在超时前等待已有请求完成。

## MCP 工具

在 `internal/mcp/` 集中注册工具，按业务模块组织定义，便于从一个入口查看全部工具。

- `server.go` 创建服务，通过 `registerTools` 显式调用各模块的注册函数。本轮仅调用 `registerTokenWhitelistTools`。
- `token_whitelist.go` 定义并注册 [`list_whitelisted_tokens`](../../standards/mcp-tool-spec.md#工具命名)，负责工具描述、输入输出 Schema 和处理函数。处理函数调用 Service 查询白名单。

### Schema 定义

- 输入由 `jsonschema.For` 从 Go 结构体推导，注册前为必填整数 `chainId` 补充枚举 `[1030, 71]`，让客户端在发现工具时获知支持的网络。
- 输出由官方 Go SDK 从返回结构体推导，包含 `chainId` 和 `tokens`。

白名单查询仅有参数错误。保留 SDK 校验，由中间件将该工具的错误文本统一为 `chainId` 传参提示，避免回显输入和内部类型信息。协议错误沿用 SDK 处理。

## 测试与链上核验

- **本地回归**　`go test ./...` 验证配置加载、白名单数据、网络隔离和 `/health`。通过 MCP 客户端连接本地 `/mcp`，按 [Spec 验收标准](spec.md#验收标准)验证工具发现、调用结果和错误处理。
- **链上核验**　平时按需执行，本轮验收时运行 `go test -tags=integration -count=1 ./...`，禁用测试结果缓存。使用 `go-ethereum` 只读核对两网的 `chainId`，每个网络固定一个区块高度，逐项核验[首批白名单](whitelist.md)的合约代码、名称、符号和精度。

按[验收记录](../../standards/workflow.md#验收记录)要求记录网络、区块高度和核验结果。RPC 不可用时，将受影响的项目标为未验证。
