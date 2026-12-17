# MCP 工具通用规范

## 网络选择

依赖网络的工具必须显式传入整数 `chainId`，仅支持 Conflux eSpace 主网 `1030` 和测试网 `71`。

缺失、类型错误或网络不受支持时，返回参数错误并停止执行。不转换字符串，不默认选择或自动切换网络。

## 成功结果

- 工具声明 `outputSchema`，在 `structuredContent` 中返回符合该 Schema 的业务数据。
- 在 `content` 的文本块中返回同一份数据的 JSON 文本，兼容仅读取文本的客户端。
- 业务数据不加 `code`、`message`、`success`、`data` 等通用包装。涉及网络的查询在业务数据顶层返回 `chainId`。

## 错误处理

- 遵循 [MCP 错误处理规范](https://modelcontextprotocol.io/specification/latest/server/tools#error-handling)。协议错误和工具参数校验优先交由 SDK 处理。
- 工具执行失败（含参数校验失败）时返回 `isError: true`，用简短文本说明原因，必要时给出纠正或重试建议。
- 错误信息不得包含敏感信息、内部堆栈或未脱敏的上游错误。
