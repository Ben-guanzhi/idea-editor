# idea-editor 项目计划

> 依据 `.agents/skills/idea-editor-evolution/SKILL.md` 生成，并对照
> [openidea](https://github.com/l0ng-ai/openidea) 与
> [Lithe-IDEA](https://github.com/1lck/Lithe-IDEA) 的能力面整理。
> 最后更新：2026-11-23

## 1. 目标与非目标

**目标**：在 Wails v3（Go + React/TS）上做一个启动快、常驻小、IDEA 操作习惯的 Java/Spring Boot 工作台：项目树、tab 编辑器、Git 工具窗口、按需 LSP/构建/调试、Search Everywhere。

**非目标**（近期不做）：
- 复刻 IDEA 的代码洞察深度（类型推断、重构引擎）。
- 自研 LSP / DAP 协议栈；只做客户端与编排。
- 插件市场、多语言一等支持、协作编辑。
- 云端同步、账号体系。

**性能预算**（对标参考项目）：冷启动到可交互 < 2s，常驻内存 < 300MB，空闲 CPU ≈ 0，无常驻轮询。

## 2. 现状盘点

| 能力 | 状态 | 位置 | 说明 |
| --- | --- | --- | --- |
| 三栏布局 / 工具窗口切换 | ✅ 可用 | `App.tsx` | 左侧栏 + 编辑器 + 右侧 Git/Debug/Terminal 页（可隐藏） |
| 文件树 | ✅ 可用 | `ProjectTree.tsx` + `useIDE.ts` | 真实 `ReadDirTree`（深度 6），展开/折叠、当前文件高亮、脏标记 |
| Quick Open（`Ctrl+P`） | ✅ 可用 | `fileindex.go` + `QuickOpen.tsx` + `fuzzy.ts` | 项目打开时 walk 一次建缓存索引（≤20000 文件，跳过 `.git`/`target`/`node_modules` 等），子序列模糊匹配、↑↓/Enter/Esc |
| 动作注册表 / 命令面板 | ✅ 可用 | `lib/actions.ts` + `CommandPalette.tsx` | 单一 `ActionDef[]` 驱动：命令面板（`Ctrl+Shift+P`）+ 全局快捷键（`useKeybindings`），`when` 控制可用性；新增命令只需加一条 | 
| 文件读写/新建/删除/重命名 | ✅ 可用 | `ideservice.go` / `useIDE.ts` / `ProjectTree.tsx` | 读写在 UI 内已接（打开/保存）；树右键菜单提供 New File / New Folder / Rename / Delete / Refresh，重命名会同步 tab 路径，删除会关闭受影响 tab |
| 编辑器 | ✅ 可用 | `EditorPane.tsx` | CodeMirror + Java 语法 + one-dark；`Ctrl+S` 保存；每个 tab 独立 undo 历史，切 tab 恢复光标/滚动 |
| tab 管理 | ✅ 可用 | `EditorTabs.tsx` + `useIDE.ts` | 真实 tab、脏标记、关闭、切换 |
| 最近项目 | ✅ 可用 | `useIDE.ts` + `localStorage` | 最多 5 条，启动恢复上次项目 |
| 打开项目对话框 | ✅ 可用 | `projectopen.go` + `App.tsx` | 标题栏 “Open…” → 目录选择 → 刷新树/最近项目 |
| Spring Boot 生成 | ✅ 后端 | `ideservice.go` | 前端未提供入口 |
| Git 基础（status/diff/stage/unstage/discard/commit/log/branches/checkout/create/delete/fetch/pull/push/stash/abort/cherry-pick/init） | ✅ 可用 | `gitstatus.go` + `GitPanel.tsx` | 结构化 status（分支 + 逐文件 X/Y + 冲突/未跟踪/重命名），分「Staged / Changes」两段，多选部分暂存/取消暂存，双击看暂存区或工作区 diff，只提交已暂存（提交按钮在无暂存或无消息时禁用） |
| Git 高级（blame/文件历史/worktree/commit 详情） | ✅ 后端 | `gitadvanced.go` | 无 UI |
| 文本搜索 | ✅ 后端 | `search.go` | Search Everywhere 文本源已接 |
| LSP 会话状态机 | ✅ 可用 | `lsp.go` + `lspclient.go` | `stopped → initializing → ready/error`；`StartLSP` 完成 initialize/initialized 握手后才置 ready，状态栏显示 phase；打开项目时自动启动（jdtls 缺失只进状态栏，不弹错误）；客户端独占 stdout 读取线程，按 id 派发响应、转发通知，并**应答服务器发起的请求**（`workspace/configuration`、`client/registerCapability`、`window/workDoneProgress/create` 等，否则 jdtls 启动会静默卡住）；请求带超时（initialize 3 分钟，其余 20 秒）并在超时后发 `$/cancelRequest`；`$/progress`、`language/status` 以 `lsp:progress` 显示在状态栏 |
| Java 工具链自备 | ✅ 可用 | `lsp_provision.go` + `lsp.go` + `lspclient.go` | 参照 Zed 的 Java 扩展：启动时按 `JAVA_HOME` → `PATH` → 已下载运行时 → 常见安装目录的顺序找 Java，只有 ≥25 才用来跑服务器（jdtls 1.63 的 bundle 要求 osgi.ee JavaSE 25；17/21 之类会被记下但不用）；缺 Java 或 jdtls 时自动从 Adoptium 下载 JRE、从 Eclipse 下载 jdtls，解压到 `<UserConfigDir>/idea-editor/servers/`（先解压到 `.partial` 再改名，中断不会留下半装的运行时）；每个项目根按绝对路径哈希得到独立的 jdtls workspace（放在同一 `servers/workspaces/` 下，不再写进项目目录）；启动命令是 `java -jar plugins/org.eclipse.equinox.launcher_*.jar -configuration <servers/jdtls-config/…> -data <workspace>`，配置目录从发行版复制一份可写副本，安装目录只读也能跑；准备过程在后台执行（不阻塞 Wails 调用），`lsp:status` 带去重的 `hint` / `action` 字段，状态栏据此显示可操作提示和 “Download JDK + jdtls” 按钮；启动失败时把服务器 stderr 尾部写进状态栏消息 |
| LSP 文档同步 | ✅ 可用 | `lsp_documents.go` + `lspclient.go` + `useIDE.ts` | `didOpen` / `didChange`（全量同步，250ms 防抖）/ `didSave`（含 text）/ `didClose`；打开文件、编辑、保存、关闭 tab、重命名/删除目录都会同步；Go 侧为每个 URI 维护单调递增 version，重复 `didOpen` 退化为 `didChange` |
| LSP 诊断（Problems） | ✅ 可用 | `lspclient.go` + `ideservice_diagnostics.go` + `ProblemsPanel.tsx` | `textDocument/publishDiagnostics` → `lsp:diagnostics` 事件（URI + version + message/severity/line）→ Problems 工具窗口：按文件分组可折叠、当前文件优先、All/Errors/Warnings 过滤、Click 定位到行；旧 version 的诊断批次被丢弃，关闭/删除文件时清除其诊断；当前文件的诊断同时画到编辑器行号槽（每行一个标记，取最严重级别，悬停看全部消息）；状态栏显示 `N errors, M warnings`，点击跳到下一个问题并打开 Problems 面板；`F2` / `Shift+F2` 在问题间循环（当前文件优先、逐行、末尾回绕，切换文件后从头开始） |
| LSP 导航（definition/hover） | ✅ 可用 | `lspclient.go` + `EditorPane.tsx` + `App.tsx` | hover：编辑器上报真实光标行列，悬停（250ms）→ `Hover(path,line,col)` → CodeMirror tooltip（代码块 + 文档），仅在 `ready` 时发请求。定义：`Ctrl+Click` / `F12` → `Definition(path,line,col)`（接受 `Location[]` / `LocationLink[]` / 单对象）→ 跳到目标行列；`Alt+Left` 返回栈（最多 50 层，切项目清空）。Find Usages：`Alt+F7` → `References(path,line,col,true)` → 弹层列表（文件:行:列 + 源码行预览），点击跳转并进返回栈。 |
| Search Everywhere（文件/符号/文本） | ✅ 可用 | `SearchEverywhere.tsx` + `search.go` + `lspclient.go` | `Ctrl+Shift+F` 统一弹层：All / Files / Symbols / Text 四个来源标签（`Tab` 循环切换），结果按 Files → Symbols → Text 分组共用一套 `↑↓` + `Enter`。Files 用本地文件索引 + `rankFiles` 评分高亮，空查询列出文件；Symbols 在 LSP `ready` 时防抖调 `WorkspaceSymbol`（`workspace/symbol`，兼容 `SymbolInformation` 与无 range 的 `WorkspaceSymbol`，上限 200）；Text 走 `SearchText`（大小写 / 正则开关，上限 200 条，仅文本模式显示开关）。各路请求带序号码丢弃过期响应，跳转共用返回栈 |
| 构建（Maven/Gradle） | ✅ 后端 | `runner.go` + `projectmodel.go` | 无专属 Build 工具窗口 |
| 运行进程管理 | ✅ 后端 | `runner.go` | 无 Run 面板接线 |
| 调试 | ⚠️ 伪调试 | `ideservice.go` | 仅 JVM `-Xrunjdwp` 端口 + 日志流，断点不生效 |
| 代码操作（quick fix / refactor / source） | ✅ 可用 | `lspclient.go` + `codes.go` + `CodeActionMenu.tsx` | `Alt+Enter` / `Ctrl+Shift+Y` 弹统一弹层：有选区时 range 取选区（extract 类重构需要知道提取什么），否则取光标所在标识符，并把该 range 上的诊断原样回传，jdtls 才会给出 quick fix 与 refactor；执行走 `ApplyCodeAction`（内联 edit 与 `action.command` 都支持；只有 `data` 的惰性 action 先走 `codeAction/resolve`）。服务端标 `disabled` 的 action 灰显并显示原因、点不动。应用前先保存受影响的脏缓冲，写盘用临时文件 + rename，覆盖前存一条本地历史；整份 edit 先给所有涉及路径拍快照，中途失败（版本过旧、range 不匹配、重命名撞名）会整体回滚；服务端返回的最终内容直接回填缓冲，避免旧文本再被保存覆盖 |
| Rename 重构 | ✅ 可用 | `codes.go` + `lspclient.go` + `useIDE.ts` | `Shift+F6` → 先问 `textDocument/prepareRename`（不可命名的位置直接提示，占位符用服务端给的当前名字），再发 `textDocument/rename` → 整份 WorkspaceEdit（跨文件）由同一套引擎落地；rename 类的文件操作把 tab 搬到新路径（光标/位置不丢），不是关掉旧 tab |
| Optimize Imports / Format / 保存动作 | ✅ 可用 | `codes.go` + `App.tsx` | `Ctrl+Alt+O` 发 `source.organizeImports`（整文件 range，末位置取文档末尾）；`Ctrl+Alt+L` 发 `textDocument/formatting` 并由同一套 workspace-edit 引擎落地。命令面板可分别开关 “Optimize Imports on Save” 与 “Format on Save”，显式保存（`Ctrl+S` / 标签页保存）成功后按 format → organize 的顺序执行；30 秒自动保存只写盘，不跑这两个动作，避免在用户打字时静默重排代码、让光标跳走 |
| 保存冲突保护 | ✅ 可用 | `saveguard.go` + `useIDE.ts` | 保存前由 Go 比对磁盘内容与 buffer 载入时的内容：文件在外部被改过（formatter / build / checkout / 别的编辑器）就不写盘，返回 false，前端确认后才强制覆盖（被覆盖的版本仍进本地历史）。代码操作前的自动保存遇到冲突会中止整个操作，避免服务端 range 落在编辑器还持有旧文本上。同一文件的保存串行执行（自动保存与 `Ctrl+S` 撞在同一写盘上时，后一个从 `tabsRef` 重新读取期望值，而不是把前一个的写盘误判成外部改动）；缓冲只按**实际写盘的那份文本**标为干净，写盘期间继续输入的部分仍然算脏；自动保存遇到冲突不弹模态框，只在状态栏提示跳过 |
| 未保存保护 | ✅ 可用 | `useIDE.ts` + `session.go` + `main.go` | 关闭脏 tab / 切换项目弹确认；窗口关闭由 Go 钩子拦截（`WindowClosing` → `shouldBlockClose` → 前端确认 → `ConfirmClose`） |
| 大文件/二进制保护 | ✅ 可用 | `ideservice.go` | `ReadFile` 拒绝 >2 MiB 与含 NUL 的文件，错误信息进状态栏 |
| 本地历史（`Ctrl+Shift+H`） | ✅ 可用 | `localhistory.go` + `HistoryPanel.tsx` + `lib/diff.ts` | 每次保存前把被替换的内容存到用户配置目录 `idea-editor/history/<hash>/`（跳过新文件、>2 MiB、与上一条完全相同的内容；每文件最多 40 条，自动淘汰最旧）。面板可把快照与当前 buffer 做 unified diff 或看原文，恢复时写回文件并把被替换内容再存一份（恢复本身可回退）；`lib/diff.ts` 的行着色同时被 Git diff 复用 |
| 文件变更监听 | ✅ 可用 | `watcher.go` + `useIDE.ts` | fsnotify 递归监听当前项目（跳过 `.git`/`target`/`node_modules` 等，事件去抖 400ms，无常驻轮询），项目切换或窗口关闭即停；外部改动与语言服务器自己的写盘都走同一个 `files:changed` 事件，刷新树、索引、Git 与干净缓冲 |

## 3. 与参考项目的差距

| 维度 | openidea / Lithe | 本项目 | 差距等级 |
| --- | --- | --- | --- |
| 编辑器体验 | 原生渲染、多光标、大文件 | CodeMirror 未挂载 | 高 |
| 导航 | Search Everywhere（文件/符号/动作）、Go to Definition | Search Everywhere（文件/符号/文本）、Go to Definition（`Ctrl+Click`/`F12` + `Alt+Left` 返回栈）已接；动作源由 `Ctrl+Shift+P` 命令面板覆盖 | 中 |
| Git | 分栏/行内 diff、历史图、worktree 管理 | 命令后端齐全，UI 极薄 | 中 |
| 调试 | DAP 全流程（断点/单步/变量/调用栈） | 只有 JVM 端口 | 高 |
| 构建/运行 | Run Services、目标发现 | 有通用 runner，无目标模型 | 中 |
| 插件 | WASM / 多语言 SDK | 无 | 低（暂不做） |
| AI Agent | 内置 chat + MCP | 无 | 低（暂不做） |
| 性能 | 事件驱动、懒加载 | 结构已符合，但 UI 每次全量重渲染 | 低 |

## 4. 里程碑

每个里程碑都是可独立验收的一组垂直切片；验收命令统一为：

```bash
cd frontend && npx tsc --noEmit
cd .. && wails3 build
```

### M1 · 骨架接线（1–2 天）

目标：把已有后端能力接到 UI，去掉假数据。

- [x] **拆分 UI**：`App.tsx` 只留布局；`hooks/useIDE.ts` 持有项目/树/tab/Git 状态；`components/` 放 ProjectTree、EditorTabs、EditorPane、GitPanel、DebugPanel。
- [x] **真实文件树**：调用 `ReadDirTree(projectPath, 6)`，展开/折叠、当前文件高亮、未保存标记、点击打开文件。
- [x] **打开项目入口**：标题栏 “Open…” → `OpenProjectDialog()`，成功后写入最近项目并刷新树/Git。
- [ ] **新建 Spring Boot 项目入口**：对话框（name/group/artifact/java/spring）→ `GenerateSpringBootProject`。
- [x] **真实 tab**：`EditorTab[]`（path/name/content/savedContent），打开/切换/关闭，未保存显示 ●（关闭前提示未做）。
- [x] **挂载 CodeMirror**：`@uiw/react-codemirror` + `lang-java` + `one-dark`，`Ctrl+S` → `WriteFile`。
- [x] **文件操作右键菜单**：新建文件/文件夹（`PromptDialog` 输名）、重命名、删除（二次确认）、刷新；目录重命名会重写其下已打开 tab 的路径。

> 注：前端现在直接调用 `frontend/bindings` 里生成的绑定（`Call.ByID`），不再走不存在的 `window.IDEService`；树与搜索共用的 `.git`/`node_modules`/`target`/`dist`/`build` 目录已在 Go 侧跳过。

验收：打开任意 Java 项目，树与磁盘一致；编辑保存后 `git status` 能看到改动。

### M2 · 编辑器与导航（2–4 天）

- [x] **Quick Open（`Ctrl+P`）**：`BuildFileIndex` 建项目文件索引（写入新文件/删除/重命名时失效重建），子序列评分排序 + 匹配字符高亮；外部新增文件需重新打开项目或触发失效后才会出现（文件监听在后续切片）。
- [x] **Search Everywhere — 文本源**：`Ctrl+Shift+F` 弹层（复用 QuickOpen 样式），250ms 防抖调 `SearchText`，大小写 / 正则开关，`↑↓` + `Enter` 或点击跳转并进返回栈，上限 200 条并提示截断。
- [x] **Search Everywhere — 文件名 / workspace symbol 源**：把 QuickOpen 的文件名与 LSP workspace symbol 并入同一弹层；All / Files / Symbols / Text 四个来源标签，结果分组共享同一选择与回车跳转。文件名用本地索引 + `rankFiles`，symbol 新增 Go `WorkspaceSymbol`（`workspace/symbol`，兼容两种返回形状）并在 `capabilities.workspace.symbol` 中声明。
- [x] **Go to Definition**：`Ctrl+Click` / `F12` 跳转（支持 `Location`/`LocationLink`），`Alt+Left` 返回栈；文件打开后按行列定位。
- [x] **Find Usages**：`Alt+F7` 发 `textDocument/references`（includeDeclaration），弹层 lister 显示相对路径、行:列与源码行预览，点击跳转；空结果在状态栏提示。
- [x] **诊断展示**：`textDocument/publishDiagnostics` → `lsp:diagnostics` → Problems 工具窗口（按文件分组/过滤、点击跳转到对应行、按 version 丢弃过期批次、关闭文件即清理）。编辑器行号槽 gutter 标记（最严重级别着色 + 消息 tooltip）、状态栏 `N errors, M warnings` 与 `F2`/`Shift+F2` 问题循环（当前文件优先、去重到行、回绕；状态栏点击跳到下一个）已接。
- [x] **LSP 地基**：文档同步（didOpen/didChange/didSave/didClose）、打开项目自动启动、应答服务器发起的请求、请求超时与 `$/cancelRequest`、`$/progress` 进状态栏。没有文档同步时所有 LSP 请求都对着磁盘旧文本计算。
- [x] **hover 接线**：编辑器上报真实光标行列（不再写死 `0,0,1`）；悬停时 `textDocument/hover` 结果以编辑器 tooltip 展示（代码块 + 文档分开渲染），LSP 未 ready 时不发请求。
- [x] **补全接线**：`Ctrl+Space` 用 `textDocument/completion`（`triggerKind: 1`，声明 `snippetSupport:false` 只收纯文本）；Go 侧 `Completion` 把 `CompletionItem[]` 与 `CompletionList` 两种返回统一成 `{label, kind, detail, container, insertText, deprecated}`（`textEdit.newText` 优先于 `insertText`，无则用 label，上限 300）。编辑器在光标处按标识符前缀定位替换范围，弹层复用 Search Everywhere 行样式，`↑↓` 循环、`Enter`/`Tab` 插入、`Esc` 关闭、继续打字本地过滤；LSP 未 ready 不弹。
- [x] **补全自动 import**：`additionalTextEdits` 随候选一起下发（`extraEdits`），接受时与插入文本放进同一个 CodeMirror transaction，光标随变更映射，不会落在 import 行前面。
- [ ] **补全续做**：`textEdit.range` 与当前词范围不一致时按服务器范围替换、文档/签名详情面板。
- [x] **文件变更刷新**：fsnotify 事件驱动监听项目（非轮询），外部改动刷新树/索引/Git 与干净缓冲；项目切换即停。
- [x] **代码操作解耦**：code action 不再只挂在 Problems 面板上——光标处（Alt+Enter）、Problems 行（🔧）与命令面板共用 `CodeActionMenu`，无诊断的位置也能拿到 generate/surround/refactor。
- [x] **WorkspaceEdit 全形状**：`changes` 与有序 `documentChanges`（版本化文本编辑 + create/rename/delete 文件操作），支持“创建类”这类 quick fix；版本比本地新时拒绝应用，越界/重叠区间报错而不是悄悄写坏文件。

验收：在 Spring Boot 项目里 `Ctrl+点击` 能跳转；搜索到方法名能定位；错误行有标记。

### M3 · Git 深化（2–3 天）

- [x] **变更列表**：`GitStatusDetailed` 解析 `git status --porcelain=v1 -z`（NUL 分隔，处理重命名/空格/unicode），返回分支 + `GitFileChange[]`，前端支持单选/多选。
- [x] **部分暂存**：选中行 → `GitStage(repo, [路径...])`；空数组仍等价 `add -A`，所以前端一律传显式路径。
- [x] **Diff 视图**：双击文件 → `GitDiff` 文本 diff，「Working tree / Staged」切换，按行着色（+/-/@@）；未跟踪文件提示先暂存。
- [x] **提交区**：只提交已暂存；空消息或无暂存时按钮禁用；成功后刷新状态。
- [ ] **历史与分支**：`GitLog` 列表 + `GitBranches` 切换/新建/删除；`GitShowCommit` 详情。
- [ ] **blame / 文件历史**：编辑器行尾 blame 与文件历史面板（`gitadvanced.go` 已就绪）。
- [ ] **worktree**：列表 + 添加/移除（`GitWorktreeList/Add/Remove`）。

验收：能完成“改两个文件 → 只暂存一个 → 写消息提交 → 在 log 里看到”全流程。

### M4 · 构建、运行与调试（3–5 天）

- [ ] **Build 工具窗口**：识别 Maven/Gradle（`DetectProjectType`），常用目标（compile/test/package），输出走 `run:output` 事件流。
- [ ] **Run 配置模型**：`{name, type: spring-boot|java-main|command, target}`，持久化到项目内 `.idea-editor/run.json`。
- [ ] **Run 面板**：启动/停止/多实例列表（`ListRuns`/`StopRun`），输出可滚动、可清空。
- [ ] **真正的 Java 调试**：引入 DAP 客户端 + `java-debug` 插件（jdtls 扩展），实现 `setBreakpoints` / `configurationDone` / `threads` / `stackTrace` / `variables` / `continue` / `next` / `stepIn` / `stepOut`；现有 `ToggleBreakpoint` 保留为 UI 状态，实际下发 DAP。
- [ ] **调试面板**：调用栈、变量、断点列表；`debug:output` 继续承载日志。
- [ ] **降级**：无 JDK / 无 jdtls / 无 java-debug 时，面板显示安装指引而不是报错弹窗。

验收：在生成的 Spring Boot 项目中打断点，`Start Debug` 后命中，能单步并看到变量值。

### M5 · 打磨与可选扩展（按需）

- [x] 快捷键体系：由动作注册表驱动（`Ctrl+P` 文件、`Ctrl+Shift+P` 命令、`Ctrl+S` 保存、`Ctrl+W` 关标签、`Ctrl+O` 开项目、`Ctrl+B` 切换工具窗口、`Ctrl+Shift+G` Git、`Ctrl+Shift+H` 本地历史、`F2`/`Shift+F2` 问题循环、`F12` 跳定义、`Alt+F7` 查找用法、`Ctrl+Shift+F` Search Everywhere、`Alt+Left` 返回）；运行/调试快捷键等对应面板落地后再注册。
- [x] 本地历史快照：保存前为旧内容留档（存于项目之外，不进树/索引/git status），可与当前 buffer 对比并一键恢复——没有 git 的项目也能找回上一版。
- [x] 大文件与二进制保护：>2 MiB 与含 NUL 的文件在 `ReadFile` 拒绝并给出可读原因（状态栏提示，非只读打开）。
- [ ] 主题与字号设置持久化（`localStorage` 或 `.idea-editor/settings.json`）。
- [ ] 可选：AI 助手面板（走用户自带 API Key，服务端不落盘）。
- [ ] 可选：插件接口草稿（先定义 manifest，不实现沙箱）。

## 5. 风险与对策

| 风险 | 影响 | 对策 |
| --- | --- | --- |
| `App.tsx` 单文件继续膨胀 | 改动易引入 JSX/类型错误，已发生过 TS1005 | M1 内拆分为 `components/`（Tree、Tabs、GitPanel、DebugPanel、SearchEverywhere） |
| jdtls 会话管理不完整 | 补全/诊断时有时无 | 已引入单例 LSP 客户端 + 初始化握手状态机，状态栏显示 `initializing/ready/error`；若服务器自行退出会自动回落 stopped |
| 调试误判 | 用户以为断点生效 | M4 前在 UI 明确标注“日志模式”，接入 DAP 后再改为真实断点 |
| 进程泄漏 | 常驻内存上升 | 所有 `Start*` 必须配对 `Stop*`；窗口关闭时统一清理 |
| 正则解析 Gradle | 复杂构建脚本识别失败 | 失败时回退到“手动命令”模式，不阻塞其他功能 |

## 6. 建议执行顺序

1. M1 全部（骨架接线）——收益最大、风险最低。
2. M3 的“变更列表 + 部分暂存 + diff + 提交”——Git 是本项目当前最强后端。
3. M2 的 Search Everywhere 与定义跳转。
4. M4 的 Build/Run 面板，最后做 DAP 调试。
5. M5 按反馈挑选。

## 7. 首个迭代的三个切片

1. `ReadDirTree` → 真实文件树（含展开状态）。
2. `ReadFile`/`WriteFile` + CodeMirror 挂载 → 可编辑可保存。
3. `OpenProjectDialog` + 最近项目 → 完整“打开项目”路径。

完成这三片即可替换掉当前所有假数据，为后续里程碑提供真实基础。
