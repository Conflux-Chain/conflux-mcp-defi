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

| 场景 | 命令 |
|---|---|
| 本地前台运行 | `go run ./cmd/defi-mcp` |
| Linux 首次启动或更新（`git pull --ff-only` 后编译） | [`./scripts/start.sh -u`](scripts/start.sh) |
| Linux 日常启动或重启（复用 `run/defi-mcp`） | `./scripts/start.sh` |
| 仅停止服务（先核对 PID） | `kill <PID>` |

**服务器配置**　默认仅监听本机。需要内网访问时，可将 [.env.example](.env.example) 复制为 `.env`，设置 `DEFI_MCP_ADDR=10.0.0.10:9000`（替换为实际地址和端口）。环境变量优先于 `.env`。

**重启**　脚本会按 `run/defi-mcp.pid` 停止旧进程，再用 `nohup` 后台启动。执行前请确认 PID 属于本服务。若旧进程已退出，先删除残留的 PID 文件。

### 连接验证

脚本输出 PID 时，服务可能尚未就绪。请核对 `run/defi-mcp.log` 中本次启动的监听地址，并检查服务健康状态。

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
| 本地 MCP 并发与上游故障测试 | `go test -count=1 -timeout=6m -v ./cmd/defi-mcp -run '^TestMCPLoad' -args -mcp-load` |
| 主网及测试网只读集成测试 | `go test -tags=integration -count=1 -v ./...` |

[#23 压测](https://github.com/Conflux-Chain/conflux-mcp-defi/issues/23)仅使用本机模拟上游。默认回归运行小样本，加 `-mcp-load` 后跑完整场景。模拟上游每次 HTTP 请求等待 2 ms，故障阶段分别耗尽配额、返回 503 或等待客户端超时。完整压测将测试进程的 HTTP 空闲连接上限设为每个主机 256、总计 512，避免本机端口耗尽。

[CI](.github/workflows/ci.yml) 检查格式和模块一致性，执行静态分析、默认测试（含数据竞争检测）及构建。

### Agent 对照评测

用[同一批任务和固定数据](docs/iterations/010-agent-evaluation/spec.md#首轮任务)比较两组表现。A 组使用通用工具，B 组额外接入本地 DeFi MCP。评测程序自行启动本地服务，链上余额和报价的实时变化不影响评分。两网只读抽查单独进行。

先用 `go run ./cmd/defi-eval preview` 查看任务和请求上限。预览、离线重评和默认回归都无需模型密钥。Windows 上若默认编译的程序无法启动，可直接用下方的 `go run` 命令，或用 `go build -ldflags=-w -o defi-eval.exe ./cmd/defi-eval` 编译。

**试跑和正式运行可能产生费用。** 在环境变量或根目录 `.env` 中设置 [评测配置](.env.example) 的三项值。

| 配置 | 填写内容 |
|---|---|
| `DEFI_EVAL_BASE_URL` | 兼容 OpenAI Chat Completions 的 API 基础地址，含版本路径，程序自动追加 `/chat/completions` |
| `DEFI_EVAL_MODEL` | 支持工具调用的模型名，建议指定固定版本 |
| `DEFI_EVAL_API_KEY` | 模型服务的 API 密钥 |

| 操作 | 命令 |
|---|---|
| 试跑第 3 题，检查两组的工具调用和 Token 用量，最多 32 次模型请求 | `go run ./cmd/defi-eval pilot -case 3` |
| 执行全部 36 对，含重试最多 1,152 次模型请求 | `go run ./cmd/defi-eval run` |
| 单独重跑第 3 题的 3 对，最多 96 次模型请求 | `go run ./cmd/defi-eval run -case 3` |
| 离线重评最近一次全量运行 | `go run ./cmd/defi-eval score -latest` |
| 离线重评指定运行 | `go run ./cmd/defi-eval score -run <运行编号>` |

每次运行单独保存在 `run/eval/<运行编号>/`。打开 `report.md` 查看结果，点击组别可追溯到单次执行记录。`manifest.json` 保存运行条件，`report.json` 保存评分明细。用相同的样本和评分版本离线重评，结果另存为 `rescore-*.md` 和 `rescore-*.json`，保留原报告。

## 项目文档

- [产品需求](docs/PRD.md)
- [技术架构](docs/architecture.md)
- [工程规范](docs/standards/README.md)
- [迭代索引](docs/iterations/README.md)
- [项目待办](https://github.com/Conflux-Chain/conflux-mcp-defi/issues)
- [AI 开发约定](AGENTS.md)
