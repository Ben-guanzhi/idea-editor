---
name: idea-editor-evolution
description: 在 Wails v3（Go + React/TypeScript）的 IntelliJ IDEA 风格轻量编辑器中迭代功能时使用。覆盖架构边界、垂直切片交付、按需 LSP/构建/调试、工具窗口与搜索、验证清单和常见坑。适用于功能规划、代码评审和里程碑拆分，参考 openidea（Rust/Tauri）与 Lithe-IDEA（Viva/Go + Rust Core）的工程实践。
---

# IDEA 风格轻量编辑器演进技能

## 何时使用

- 要给本项目新增一个用户可见能力（工具窗口、搜索、Git 操作、运行/调试、重构）。
- 要评估架构是否走偏，或决定某个能力放 Go 侧还是前端。
- 要把一个模糊需求拆成可交付、可验证的里程碑。
- 要避免 JVM/进程/依赖常驻导致“越做越重”。

## 参考项目给的结论

| 观察 | openidea | Lithe-IDEA | 对本项目的含义 |
| --- | --- | --- | --- |
| 核心语言 | Rust 核心 + Tauri | Go 工作台 + Rust Core（JSON C ABI） | 核心逻辑与 UI 分离；本项目 `IDEService` 已承担该角色，继续强化而不是让前端拼字符串 |
| 外部能力 | 插件 + LSP | 按需插件（LSP/构建/调试） | 外部工具一律懒启动、可停止、失败可降级 |
| 交互模型 | IDEA keymap、工具窗口、Search Everywhere | 同上 + 深 Git / worktree | 布局与快捷键是产品力，不是装饰 |
| 性能预算 | 冷启动 ~1s、常驻 ~170MB | 冷启动 ~1s、常驻 ~171MB | 禁止无条件轮询/常驻 watcher；用事件驱动 |
| 插件化 | WASM 沙箱插件 | 独立插件包 + 市场 | 本项目先做“内置能力矩阵”，插件化留到接口稳定后 |

## 核心原则

1. **单一服务边界**：前端只调用 `window.IDEService.<Method>(...)` 或订阅 `application.Event`；任何文件/进程/Git 语义都在 Go 侧实现。前端不做路径拼接、不做 git 参数拼装。
2. **事件流而非轮询**：长任务（LSP 日志、构建、run、debug）通过 `app.Event.Emit("run:output" | "debug:output" | "lsp:status", ...)` 推送；前端订阅并在卸载时取消。
3. **按需启动，空闲为零**：LSP、Maven/Gradle、调试器只在用户显式操作时启动；停止路径必须存在（`StopLSP` / `StopRun` / `StopDebug`）。
4. **工具窗口模型**：左侧 Project、中央 tab 编辑器、右侧 Git/Terminal/Debug/Run；新能力优先作为“工具窗口的一页”或“编辑器的一种 tab”，不要新开窗口。
5. **垂直切片**：一个切片 = 一个用户动作 → Go 方法 → 事件/返回值 → 前端面板 → 验收命令。不要横向“先写完所有后端”。
6. **降级优先**：jdtls 未安装、非 git 仓库、JDK 缺失时给出可读提示，而不是崩溃或空白面板。
7. **每次提交可构建**：`npx tsc --noEmit` 和 `wails3 build` 必须为 0 退出。

## 本仓库地图

| 文件 | 职责 | 修改时的注意点 |
| --- | --- | --- |
| `main.go` | Wails app/窗口/服务注册 | 新增服务或事件在此注册；窗口尺寸/主题 |
| `ideservice.go` | 文件树、读写、Git 基础、Spring Boot 生成、断点、调试会话 | 最大的文件，新增能力优先新开文件，避免继续膨胀 |
| `gitadvanced.go` | blame、文件历史、worktree、commit 详情 | 统一走 `runGit`，错误要带 stderr |
| `lsp.go` | jdtls 探测/启停（进程级） | 目前只启动进程，不等于完成 LSP 会话 |
| `lspclient.go` | JSON-RPC 客户端（completion/hover/diagnostic/codeAction/applyEdit） | 协议层，保持无 UI 依赖 |
| `projectmodel.go` | pom/build.gradle 解析 | 正则解析足够 MVP，复杂构建交给工具链 |
| `runner.go` | 通用进程运行 + `run:*` 事件 | 进程表加锁；Stop 必须校验归属 |
| `search.go` | 文本搜索（可正则、glob、结果上限） | 跳过 node_modules/target/.git；大文件阈值 |
| `frontend/src/App.tsx` | 全部 UI（单文件） | 改动后立刻 `tsc`；JSX 三元与内联样式最易错 |
| `frontend/src/App.css` | IDEA 深色布局 | 新面板复用 `.run-output`、`.section-title` 等既有类 |

## 标准工作流

1. **盘点**：`grep -n "func (s \*IDEService)" *.go` 看现有能力面；读相关文件再动手。
2. **定义切片**：写清“用户动作 / Go 入口 / 返回或事件 / 前端落点 / 验收方式”五要素。
3. **后端先行**：新文件承载新能力；错误信息包含 stderr 或明确原因。
4. **前端接线**：`useState` + 事件订阅 + 右侧面板；绑定缺失时用 `(window as any).IDEService?.X?.()` 可选链，保证无后端时页面不白屏。
5. **验证**：
   ```bash
   cd frontend && npx tsc --noEmit
   cd .. && wails3 build
   ```
   需要交互时 `wails3 dev`；端口冲突用 `WAILS_VITE_PORT=xxxx`。
6. **同步文档**：更新 `PLAN.md` 能力矩阵与 `README.md` 的 Roadmap 状态。

## 常见坑（本项目已踩过）

- **JSX 三元缺 `}` 导致 `TS1005`**：`{cond ? (<A/>) : (<B/>)` 后必须紧跟 `}` 再闭合父标签；先跑 `tsc` 定位行号。
- **`window.application` 类型不存在**：Wails v3 事件在 `@wailsio/runtime`，临时用 `(window as any).application`，长期补 `vite-env.d.ts` 声明。
- **端口 9245 被占用**：`wails3 dev` 会直接失败；用 `WAILS_VITE_PORT` 或先确认旧 Vite 进程。
- **`GitStage(repo, [])` 语义**：空数组走 `git add -A`（兼容旧行为）。要“只暂存选中文件”必须传具体路径，不要用空数组表达“无选择”。
- **JDT LS 的 `-Xrunjdwp` ≠ 调试器**：它只是打开 JVM 远程调试端口。断点命中、单步、变量查看需要 **DAP 客户端 + java-debug 插件**（`java.debug`），否则只能看日志。
- **进程事件顺序**：`Start*` 先 `cmd.Start()` 再注册 `Wait()` goroutine，避免漏掉快速退出事件。
- **大文件编辑后先 `tsc` 再 `build`**：Vite 构建成功不代表类型正确；`build` 脚本里 `tsc &&` 已覆盖，但 `dev` 不覆盖。

## 完成定义（DoD）

- [ ] `npx tsc --noEmit` 0 错误。
- [ ] `wails3 build` 0 退出，`bin/idea-editor.exe` 可启动（WebView2 环境问题除外）。
- [ ] 新能力有降级路径：依赖缺失时显示提示文本，不崩溃。
- [ ] 没有新增常驻轮询、常驻 watcher 或无界 goroutine。
- [ ] 停止/清理路径存在，进程与 map 条目会被移除。
- [ ] `PLAN.md` 与 `README.md` 的状态与本切片一致。

## 反模式

- 在 `App.tsx` 里拼 `git`/`mvn` 命令，或直接读文件系统。
- 为了“以后可能用到”提前引入插件系统、数据库、远程协议。
- 用 `setInterval` 拉状态代替事件。
- 一次改动横跨 5 个能力却没有任何一个可独立验收。
- 把 `ideservice.go` 继续堆到 2000 行；新能力必须新文件。
