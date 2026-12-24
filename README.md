# Conflux DeFi MCP

为 AI Agent 提供 Conflux eSpace DeFi 工具的独立远程 MCP 服务，支持主网（`1030`）和测试网（`71`）。

**安全边界**　服务只读取数据并生成供钱包审阅的交易请求，不接收私钥或助记词，不签名、不广播交易。

## 功能概览

| 模块 | 已支持 |
|---|---|
| 资产管理 | CFX 和 ERC-20 余额及 USDT 估值、[Token 白名单](docs/iterations/001-token-whitelist/whitelist.md)、ERC-20 授权查询与准备 |
| 转账 | 准备 CFX 转账（含全部转出）和 ERC-20 转账 |
| 交易查询 | 单笔交易执行状态、确认数、`safe` 和 `finalized` 状态、发起地址的 CFX 和 ERC-20 净收付、实际网络费 |
| DEX | Swappi 和 WallFreeX 询价、比价与兑换准备，支持固定投入和固定产出、直兑和多跳、WallFreeX 拆单 |
| [PoS Pool](docs/iterations/007-pos-pool/spec.md) | 普通池和流动性质押池列表、收益率及服务费。普通池支持仓位查询和质押、解除、提取、领取收益的交易准备 |

[资产总览](docs/iterations/007-pos-pool/design.md#资产总览返回结构)中，`walletTotalQuote` 为钱包估值，`totalQuote` 还包含普通池本金和待领取收益。钱包 CFX 和普通池仓位在同一区块读取。ERC-20 余额和价格来自 ConfluxScan，可能滞后或遗漏。

`quote_swap` 省略 `dex` 时仍查 Swappi。将选中的 `quotes[i].quote` 传给 `prepare_swap`，详见[报价回传与复核](docs/iterations/006-wallfreex-swap/design.md#报价回传与复核)。

## 快速启动

使用 Go 1.25 或更高版本，在仓库根目录执行。

| 场景 | 启动命令 |
|---|---|
| 本地前台运行 | `go run ./cmd/defi-mcp` |
| Linux 测试服务器后台运行 | [`./scripts/start.sh`](scripts/start.sh) |

**服务器配置**　默认仅监听本机。建议将 [.env.example](.env.example) 复制为 `.env`，取消 `DEFI_MCP_ADDR` 的注释并填入实际内网地址和端口，例如 `DEFI_MCP_ADDR=10.0.0.10:9000`。环境变量优先于 `.env`。

**停止与更新**　脚本用 `nohup` 后台运行服务，日志追加到 `.run/defi-mcp.log`。更新时按启动提示用 `kill <PID>` 停止旧进程，再运行脚本。进程退出或服务器重启后需手动启动。

### 连接验证

| 项目 | 说明 |
|---|---|
| 传输协议 | Streamable HTTP |
| MCP 地址 | 默认 `http://127.0.0.1:37001/mcp`，按实际监听地址替换主机和端口 |
| 健康检查 | `GET /health` 返回 `200 OK`，正文为 `OK` |

连接后，在 MCP 客户端用 `{"chainId":1030}` 调用 `list_whitelisted_tokens`，应返回主网代币白名单。其他工具及参数可在客户端查看。

仅在受控内网中开放测试服务。公开部署前请配置 HTTPS 和访问控制。

## 测试

| 测试场景 | 命令 |
|---|---|
| 默认回归 | `go test ./...` |
| 默认回归及数据竞争检测 | `go test -race -count=1 ./...` |
| 主网及测试网只读集成测试 | `go test -tags=integration -count=1 -v ./...` |

[CI](.github/workflows/ci.yml) 检查格式和模块一致性，执行静态分析、默认测试（含数据竞争检测）及构建。

## 项目文档

- [产品需求](docs/PRD.md)
- [技术架构](docs/architecture.md)
- [工程规范](docs/standards/README.md)
- [迭代索引](docs/iterations/README.md)
- [项目待办](https://github.com/Conflux-Chain/conflux-mcp-defi/issues)
- [AI 开发约定](AGENTS.md)
