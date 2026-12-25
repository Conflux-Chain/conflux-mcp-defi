# 迭代索引

## 当前迭代

**010 · Agent 端到端评测**　[Spec](010-agent-evaluation/spec.md) · [Design](010-agent-evaluation/design.md) · [Plan](010-agent-evaluation/plan.md) · [Issue #21](https://github.com/Conflux-Chain/conflux-mcp-defi/issues/21)

## 合并记录

| 迭代 | 交付内容 | 文档 | 合并日期 | PR → `main` 提交 |
|---|---|---|---|---|
| 001 | MCP 服务基础框架、Token 白名单查询 | [Spec](001-token-whitelist/spec.md) · [首批白名单](001-token-whitelist/whitelist.md) · [Design](001-token-whitelist/design.md) · [Plan](001-token-whitelist/plan.md) | 2026-12-17 | [#4](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/4) → [`c083767`](https://github.com/Conflux-Chain/conflux-mcp-defi/commit/c08376793c2327bcb9cab64347597cd1de90143a) |
| 002 | 钱包余额及 USDT 估值 | [Spec](002-wallet-balance/spec.md) · [Design](002-wallet-balance/design.md) · [Plan](002-wallet-balance/plan.md) | 2026-12-21 | [#7](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/7) → [`57156e7`](https://github.com/Conflux-Chain/conflux-mcp-defi/commit/57156e797b28706ce6541b8c7c7ee44b9d852deb)<br>[#8](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/8) → [`babf045`](https://github.com/Conflux-Chain/conflux-mcp-defi/commit/babf04570f8c690f5f1bf4f337506ecf53b12969) |
| 003 | CFX、ERC-20 转账及转账结果核验 | [Spec](003-transfers/spec.md) · [Design](003-transfers/design.md) · [Plan](003-transfers/plan.md) | 2026-12-21 | [#10](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/10) → [`0439b29`](https://github.com/Conflux-Chain/conflux-mcp-defi/commit/0439b295e06f8f448062945104b0900707c9dfe3) |
| 004 | ERC-20 授权管理 | [Spec](004-erc20-approvals/spec.md) · [Design](004-erc20-approvals/design.md) · [Plan](004-erc20-approvals/plan.md) | 2026-12-21 | [#11](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/11) → [`cbff033`](https://github.com/Conflux-Chain/conflux-mcp-defi/commit/cbff0335d01611f5d54890665e6e0418e9b15fcf) |
| 005 | Swappi 询价、兑换及通用交易结果核验 | [Spec](005-swappi-swap/spec.md) · [Design](005-swappi-swap/design.md) · [Plan](005-swappi-swap/plan.md) | 2026-12-22 | [#14](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/14) → [`6c455e9`](https://github.com/Conflux-Chain/conflux-mcp-defi/commit/6c455e945c940d2d1351a02148e920d6fce09661) |
| 006 | WallFreeX 接入及跨 DEX 比价 | [Spec](006-wallfreex-swap/spec.md) · [Design](006-wallfreex-swap/design.md) · [Plan](006-wallfreex-swap/plan.md) | 2026-12-23 | [#15](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/15) → [`fed6577`](https://github.com/Conflux-Chain/conflux-mcp-defi/commit/fed657773a9aaa1d8e3edbf7a3278989bc7f924d) |
| 007 | PoS Pool 查询、质押操作及资产总览补全 | [Spec](007-pos-pool/spec.md) · [Design](007-pos-pool/design.md) · [Plan](007-pos-pool/plan.md) | 2026-12-23 | [#16](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/16) → [`cfcecff`](https://github.com/Conflux-Chain/conflux-mcp-defi/commit/cfcecffa38c8e178fbfb5558e150145cb7a1410b) |
| 008 | 转账与授权失败提示 | [Spec](008-transfer-approval-errors/spec.md) · [Design](008-transfer-approval-errors/design.md) · [Plan](008-transfer-approval-errors/plan.md) | 2026-12-23 | [#17](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/17) → [`ac3bc8f`](https://github.com/Conflux-Chain/conflux-mcp-defi/commit/ac3bc8fd89118c8da2e6e19c13a640292e41ebce) |
| 009 | ERC-20 交易准备安全检查 | [Spec](009-erc20-preparation-safety/spec.md) · [Design](009-erc20-preparation-safety/design.md) · [Plan](009-erc20-preparation-safety/plan.md) | 2026-12-23 | [#18](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/18) → [`bc98436`](https://github.com/Conflux-Chain/conflux-mcp-defi/commit/bc984363cbb57856ff34724167c62ae6a9ff4a8f) |

PR #7、#8、#10 的提交标题后来补上了 PR 编号。表中列出 `main` 上的新提交，文件内容与各自的原合并提交一致。

## 发布记录

截至 2026-12-25，仓库没有 [GitHub Release](https://github.com/Conflux-Chain/conflux-mcp-defi/releases)、[版本标签](https://github.com/Conflux-Chain/conflux-mcp-defi/tags)或 GitHub 部署记录。迭代 001–009 均已合并，实际发布情况尚未核实。
