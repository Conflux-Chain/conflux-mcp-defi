# MCP 工具通用规范

适用于提供结构化结果的 MCP 工具。以下为工程约定，协议要求见 [MCP Tools](https://modelcontextprotocol.io/specification/latest/server/tools)。

## 工具命名

工具名采用小写 `snake_case`，以动词开头，后接业务对象，例如 `list_orders`、`get_order`。

## 成功结果

- 工具声明 `outputSchema`，在 `structuredContent` 中返回符合该 Schema 的业务数据。
- 在 `content` 的文本块中返回同一份数据的 JSON 文本，兼容仅读取文本的客户端。
- 业务数据不加 `code`、`message`、`success`、`data` 等通用包装。

## 错误处理

- 遵循 [MCP 错误处理规范](https://modelcontextprotocol.io/specification/latest/server/tools#error-handling)。协议错误和工具参数校验优先交由 SDK 处理。
- 工具执行失败（含参数校验失败）时返回 `isError: true`，用简短文本说明原因，必要时给出纠正或重试建议。
- 错误信息不得包含敏感信息、内部堆栈或未脱敏的上游错误。

## 验收

通过标准 MCP 客户端发现并调用工具，核对输出 Schema、两种结果的一致性和错误处理。
