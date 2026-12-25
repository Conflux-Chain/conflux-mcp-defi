# 002 · 钱包余额及 USDT 估值计划

已完成 · 2026-12-21 · [Spec](spec.md) · [技术设计](design.md)

本轮改用 Scan。[PR #7](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/7) 交付资产总览，[PR #8](https://github.com/Conflux-Chain/conflux-mcp-defi/pull/8) 补强数据校验。两者均已合并。

| 顺序 | 任务 | 主要验证 | 进度 |
|---|---|---|---|
| 1 | 将白名单查询归入 `AssetService`，整理资产工具注册 | 白名单查询无网络依赖，名称、Schema 和结果保持兼容 | 完成 |
| 2 | 配置两网 Scan 地址 | [配置规范](../../standards/go-configuration.md#自动化验证)、非法 URL、两网隔离 | 完成 |
| 3 | 接入 Scan 持仓查询和按需补充的代币信息 | 用 `httptest.Server` 验证类型筛选、分页、分批、业务错误、超时与截断 | 完成 |
| 4 | 实现 `GetAssetOverview` 的持仓整理和白名单匹配 | 模拟两网、非法参数、零余额、同名合约、重复记录和白名单外持仓 | 完成 |
| 5 | 实现 USDT 估值 | 整数边界、舍入、精确合计、缺价和过期降级，明确不生成 USD 字段 | 完成 |
| 6 | 组装服务并接入 `get_asset_overview`，更新 README | Streamable HTTP 工具发现、Schema、两种响应一致性、错误脱敏 | 完成 |
| 7 | 本地回归与自审 | `go test -race -count=1 ./...`、构建、既有白名单回归 | 完成 |
| 8 | 通过 MCP 客户端执行两网真实只读验证 | 对照 Scan 核对持仓和价格，记录网络、查询时间、估值覆盖与未验证项 | 完成 |

模拟测试、两网只读验证和未验证项见 [Spec 验收记录](spec.md#验收记录)。
