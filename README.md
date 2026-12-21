# Conflux DeFi MCP

为 AI Agent 提供 Conflux eSpace DeFi 工具的独立远程 MCP 服务。

- **网络**　Conflux eSpace 主网、测试网
- **安全**　仅构造未签名交易，不接收私钥或助记词，不签名、不广播交易。
- **当前功能**　按网络查询 [ERC-20 白名单](docs/iterations/001-token-whitelist/whitelist.md)，查询 ConfluxScan 索引的 CFX 和 ERC-20 持仓及 USDT 估值

## 本地运行

在仓库根目录使用 Go 1.25 或更高版本运行 `go run ./cmd/defi-mcp`。

- MCP 客户端选择 Streamable HTTP，连接 `http://127.0.0.1:8080/mcp`。
- 调用 `list_whitelisted_tokens`，传入 `{"chainId":1030}` 查询主网或 `{"chainId":71}` 查询测试网。按网络和合约地址区分同名代币。
- 调用 `get_asset_overview`，传入 `{"chainId":1030,"address":"0x..."}` 或测试网 `chainId:71` 查询一个地址的 CFX 和 ERC-20 持仓。结果使用 USDT 作为报价单位，白名单外代币标记为 `isWhitelisted:false`。持仓来自 ConfluxScan 索引，可能存在延迟或遗漏。
- `GET /health` 返回 `200 OK`，响应正文为 `OK`。

监听地址可通过 `DEFI_MCP_ADDR` 或工作目录下的 `.env` 设置，环境变量优先。默认值见 [.env.example](.env.example)。服务默认仅监听本机，公开部署前请配置 HTTPS 和访问控制。

## 测试

[CI](.github/workflows/ci.yml) 在向 `main` 提交 PR 或推送时检查格式和模块一致性，执行静态分析、测试和构建。测试步骤通过 `go test -race -count=1 ./...` 运行所有包的默认测试并检测数据竞争。

运行 `go test ./...` 执行本地回归，验证配置、两网清单和 MCP 客户端调用。

运行 `go test -tags=integration -count=1 -v ./...` 额外执行[两网只读核验](docs/iterations/001-token-whitelist/design.md#测试与链上核验)，输出区块高度和逐合约结果。

## 功能规划

| 模块 | 能力 |
|---|---|
| 资产管理 | 资产总览、Token 白名单、授权管理 |
| 转账 | CFX、ERC-20 |
| DEX | 询价、比价、兑换 |
| PoS Pool | 质押、解除质押、提取本金、领取收益 |
| 交易查询 | 单笔交易的执行状态、实际收付、网络费 |

## 项目文档

- [产品需求](docs/PRD.md)
- [技术架构](docs/architecture.md)
- [工程规范](docs/standards/README.md)
- [迭代索引](docs/iterations/README.md)
- [AI 开发约定](AGENTS.md)
