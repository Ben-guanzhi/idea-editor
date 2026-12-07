# MCP Server（S3-2 · 已落地能力）

> 状态：主线能力（Series 3 实施阶段授权落地）。默认**关闭**。

## 使用方式

```powershell
# 启动 idea-editor 时开启 MCP stdio server（默认关闭）
$env:IDEA_MCP = "1"
go run .
```

- 传输：**仅 stdio**（JSON-RPC 2.0，一行一个请求），不监听任何 TCP 端口。
- 协议版本：MCP `2024-11-05`（initialize 协商）。
- 工具（全部只读）：
  - `list_project_files`：当前工作目录的文件索引（走 `IDEService.ReadDirTree`）；
  - `get_diagnostics`：最新 LSP 诊断快照（经 `AddDiagnosticHook` 维护，零契约改动）。
- 外部 Agent（任何标准 MCP 客户端）可通过 stdin/stdout 完成查询闭环。

## 安全边界（不可放宽）

1. **只读**：两个工具均无副作用；MCP 层没有任何写路径。
2. **敏感路径黑名单**（`internal/mcpserver/blacklist.go`）：
   `keyring.bin`、`connections.json`、`.env` 及含 `token`/`credential`/`secret`
   的路径**永不出现**在工具输出中（文件列表过滤 + 诊断 URI 逐条脱敏 + 文本级兜底）。
3. **默认关闭**：`IDEA_MCP=1` 才启动；关闭时进程行为与无此能力完全一致。
4. **R8 边界**：`mcpserver` 只依赖 `Backend` 接口，不 import 任何可选件/跨产品模块。

## 关闭开关

不设 `IDEA_MCP` 环境变量（或非 `1`）即为关闭。当前无运行时动态开关——需要永久禁用可直接移除 `mcpwiring.go` 的 `maybeStartMCPServer(svc)` 调用（单行）。

## 已知限制

- GUI 进程的 stdin 通常无 MCP 会话输入——`IDEA_MCP=1` 主要适用于**headless/管道场景**
  （如 Agent 以子进程方式启动编辑器并经 stdio 通信）。GUI 双击启动时 server 会在 EOF 立即结束，无副作用。
- 诊断快照按 URI 保留最新批次，无历史版本。
- 文件列表深度上限 6 层（复用 `ReadDirTree` 语义）。

## 测试与回滚

- 测试：`go test -count=1 ./internal/mcpserver/`（协议 4 项 + 黑名单/接线 7 项 = 11 项）；
  前端管线：`cd frontend && npm run test`（29 项）。
- 回滚：`git revert c91fac3`（接线与黑名单）/ `git revert ea5ab48`（协议骨架）/
  `git revert 2e68d1b`（前端管线）——三步相互独立，均可单独执行。
