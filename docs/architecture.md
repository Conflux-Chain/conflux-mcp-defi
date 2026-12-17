# Conflux DeFi MCP 技术架构

已确认 · 2026-12-15 · [产品需求](PRD.md) · [安全红线](../AGENTS.md#安全红线)

## 1. 架构概览

独立部署的无状态 Go 服务。按职责分为三层，所有入口共用同一套 DeFi 业务逻辑。

```mermaid
flowchart TB
    subgraph API["协议层"]
        MCP["MCP"]
        HTTP["HTTP API（可选扩展）"]
    end
    S["Service 层<br/>资产 · 授权 · 转账<br/>兑换 · 质押 · 结果核验"]
    I["基础设施层<br/>RPC · 合约交互 · 数据源"]
    MCP --> S
    HTTP -.-> S
    S --> I
```

## 2. 技术选型

| 类别 | 选型 |
|---|---|
| 开发语言 | Go |
| MCP | 遵循 [MCP 官方规范](https://modelcontextprotocol.io/specification/latest)，使用官方 Go SDK 和 Streamable HTTP |
| 区块链交互 | `go-ethereum` |
| 部署方式 | 单个二进制文件 |

### 网络选择

依赖网络的工具必须显式传入整数 `chainId`，仅支持 Conflux eSpace 主网 `1030` 和测试网 `71`。查询结果在业务数据顶层返回 `chainId`。

缺失、类型错误或网络不受支持时，按 [MCP 工具规范](standards/mcp-tool-spec.md#错误处理)返回参数错误并停止执行。不转换字符串，不默认选择或自动切换网络。

## 3. 架构分层

| 层次 | 职责 | 依赖约束 |
|---|---|---|
| 协议层 | 注册工具、解析参数、转换响应 | 只通过 Service 执行业务 |
| Service 层 | 业务校验、交易构造、结果核验 | 不依赖 MCP 或 HTTP 类型 |
| 基础设施层 | RPC 请求、合约编解码、外部数据读取 | 不依赖协议层或 Service 层 |

新增 HTTP API 时，复用 Service。接入新 DEX 时，报价比较规则放在 Service，合约调用放在基础设施层。

## 4. 代码组织

以下为建议目录，按迭代需要创建。

```text
cmd/defi-mcp/       程序入口，加载配置、组装依赖、启动服务
internal/
├── mcp/            MCP 工具注册与请求处理
├── service/        按业务划分，如 transfer、swap
└── infra/          按接入方式划分，如 rpc、contract、data
```
