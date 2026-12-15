# Conflux DeFi MCP

Conflux DeFi MCP 是面向 AI Agent 的远程 DeFi 服务，计划通过 Conflux MCP Hub 提供给 Codex、WorkBuddy 等客户端。用户可以用自然语言查询资产、发起交易并核实结果。

- **用户**可以直接表达交易意图，在钱包确认前了解费用、风险和预期收付。
- **AI Agent** 可以调用经过核验和测试的业务工具，减少临时检索、编写代码和反复试错，提高任务成功率，缩短等待时间并节省 Token。
- **Conflux 基金会与生态项目**可以通过统一的接入方式，让更多 Agent 发现和调用生态协议，减少重复开发。

服务仅面向 Conflux eSpace，支持主网和测试网。各 DApp 的网络支持范围取决于实际部署情况。

规划功能包括资产与授权管理、Token 白名单查询、CFX 和 ERC-20 转账、DEX 兑换及 PoS Pool 质押。首版交付范围待定。

交易查询由 Hub 统一提供入口。Scan Open API 提供通用交易历史和收付款记录，DeFi MCP 解析单笔交易的实际业务结果。

[产品需求文档](docs/PRD.md)
