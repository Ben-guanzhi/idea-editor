# idea-editor 演进记录：切片规划与切片 1 实施记录

> 事实优先级：实际代码/构建输出 > 决策文档 > 文件名推断。每项标注 已验证/推断/未知。
> 约束：不改 module path、Go 版本、公共契约、前后端协议；不动 go.work；不新增第三方依赖。

## 1. 切片清单与实施顺序（A）

排序原则：被依赖最多的先做，纯基础设施最后。依赖面来自实际函数级调用图（已验证）。

| # | 切片 | 涉及文件 | 依赖方向 | 测试策略 | 回滚方式 |
|---|---|---|---|---|---|
| 1 ✅ | 文件索引/监听（打开项目后端核心） | fileindex.go, watcher.go, ideservice.go(4 处), main.go(装配) | cmd → app(projectindex) → domain(fileindex, watch)；adapter=localfs/wailevents | 特征测试先行（文件/缓存/防抖/忽略/生命周期）；双模式 + 绑定零 diff | git revert 单提交 |
| 2 | 安全保存链（冲突保护→本地历史→原子写） | saveguard.go, localhistory.go, ideservice.go(WriteFile) | domain=保存判定+历史条目规则(2MiB/去重/40条淘汰/毫秒ID)；adapter=FS+用户配置目录端口 | 冲突拒绝已有 1 测试；补历史淘汰/跳过/恢复路径 | git revert |
| 3 | LSP 传输层（帧编解码+JSON-RPC 信封） | lspclient.go(仅 rpcMessage/readLSPBody/writeMessage 接缝) | domain=帧编解码；adapter=进程 stdio；app=会话编排 | Content-Length 帧/CRLF/分包/超长头的纯函数测试（P6-D07 点名接口） | git revert |
| 4 | Git 操作域（porcelain 解析） | ideservice.go(runGit), gitstatus.go, gitadvanced.go | domain=status/diff 文本→结构解析（纯）；adapter=exec git；app=repo 服务 | 解析器表驱动测试（含重命名/空格/unicode 用例） | git revert |
| 5（暂缓） | runner/search/projectmodel | runner.go, search.go, projectmodel.go | 纯基础设施，无下游依赖 | 若无耦合压力不迁移 | — |

每次一个切片；每步完成即跑：workspace `go build ./...`+`go test ./...` 与 GOWORK=off 同命令；
`./...` 的 build/ios 预存失败单独解读（见基线报告）。

## 2. 切片 1 实施记录（2026-12-05，已完成）

### 结构（新增均编译入用，无空目录）

```
internal/domain/fileindex/   纯规则：SkipDirName + Build(排序/20000 截断)（无 IO）
internal/domain/watch/       纯规则：Ignored（监听忽略清单 + 临时文件模式）
internal/app/projectindex/   端口 FileWalker/ChangeSource/Emitter + Service
                             （缓存/Touch/Invalidate/StartWatch/StopWatch/400ms 防抖循环）
internal/adapters/localfs/   filepath.WalkDir + fsnotify 实现上述端口
internal/adapters/wailevents/ application.Event.Emit("files:changed")，nil app 安全
fileindex.go / watcher.go    改写为薄传输层（绑定方法委托）
ideservice.go                struct 增 index 字段；构造器收服务；4 处调用点委托
main.go                      cmd 装配：projectindex.New(localfs…, wailevents…)
```

行为保持要点（已验证）：
- 两条忽略规则**语义不同且都保持原样**（索引跳过全部点前缀目录；监听只匹配清单+临时模式）——未顺手统一。
- `Build` 保持历史行为：恰好 20000 文件也标 `Truncated=true`（原 walker 到达上限即置位）；
  截断保留 walk 序前 20000 条再排序（结果等价；采集全量后截断仅多走 IO，纯理论差异已记录）。
- WalkDir 顶层错误沿用原「丢弃、返回已收集部分」的行为。
- `NewIDEService` 签名变更（构造器，非绑定方法，契约面不变）。

### 测试（新增 24 个 Test 函数）

- 特征测试先行（重构前对旧代码全绿后才开始搬迁）：
  `fileindex_watch_test.go` — 索引跳过规则/缓存与失效/Touch 语义/监听生命周期/
  端到端 files:changed（真实 fsnotify + 录制 Emitter）/ 忽略路径不泄漏 / 突发合并。
- 纯域：fileindex（排序/截断 wart/名称规则）、watch（忽略表）。
- 端口层（假 walker/事件源，确定性）：缓存计数/根切换/校验错误文案（"no project selected"、
  "%s is not a directory"、"no project root"）/防抖单批排序/替换式重启/错误传播。
- adapter：真实 fsnotify 流 + 停止关闭 + 忽略过滤；wailevents nil-app 不 panic。
- 时序类断言一律用宽松截止（800ms–5s），不用精确睡眠。

### 验证矩阵（切片 1 完成态，全部已验证）

| 检查 | workspace | GOWORK=off |
|---|---|---|
| `go build ./...` | 仅 build/ios 预存 FAIL | 仅 build/ios 预存 FAIL |
| `go build .` | PASS | PASS |
| `go vet ./...` | PASS | PASS |
| `go test ./...` | PASS（6 包） | PASS（6 包） |
| 覆盖率 | 根包 11.1%（基线 10.4%，无回退）；新包 fileindex/watch 100%、app 91.6%、localfs 73.7%、wailevents 50% | — |
| `gofmt -l .` | 与基线完全相同的 7 文件，无新增 | 同 |
| `wails3 generate bindings` | **零 diff**（方法 ID 2608703319、87 方法/28 模型不变） | — |
| `wails3 task build`（production） | PASS | UNKNOWN（未复跑，推断 PASS：其 go build 走显式路径） |
| `npm run build` | PASS | — |

### 已知偏差与剩余风险

- fsnotify 对刚建好的目录树在 Add 后会回放一批目录事件（OS 行为，旧 watchLoop 同样如此，
  pending 去重后一并下发）；端到端测试因此只钉「目标路径出现在批次」与「忽略路径不泄漏」，
  严格单批断言在端口层（确定性环境）。
- 索引采集在适配器内不设 20000 上限提前停止（结果等价，超大仓库多走 IO）——记录为已知取舍。
- 前端测试为 0（本切片后端侧补偿）；B3/B4（CHANGELOG/LICENSE/tag）未动，属发布闭环步骤。

## 3. 下一步（按序，不并行）

1. ~~B-切片 2（安全保存链）~~ **已完成，见 §5**。
2. ~~C-门禁接入 Taskfile~~ **已完成，见 §4/§5**（`wails3 task check`）。
3. D-发布闭环：干净 worktree 验证已完成（§4）；**B3/B4（CHANGELOG/LICENSE/tag）仍缺**。
4. E-freeOnline 章程：**未获二次授权，不执行**。
5. 切片 3（LSP 传输层帧编解码）、切片 4（Git porcelain 解析）：**待授权**。

## 4. 第三阶段补记（2026-12-05）：门禁与干净环境验证

- **边界门禁已实现**：`boundary_test.go`（根包），一条命令 `go test -run TestBoundary .`，
  覆盖 domain→app/adapters/wails/fsnotify/os/io/fs/os/exec 禁入、app→adapters/wails/fsnotify 禁入、
  adapter 互不导入、全模块零跨产品依赖（直连+传递）、go.mod 零 replace。
  匹配规则有双向单元用例（`TestViolationRules`），并以一次性探针实测「注入违规 → FAIL、
  移除 → PASS」（探针已清理）。已并入 `go test ./...`。
- **干净副本端到端验证通过**（temp 复制，排除 .git/node_modules/dist/bin/.task，零工作区写入）：
  先 `npm ci`+`npm run build`（49 包，lockfile 驱动），再 GOWORK=off `go build ./...`
  （仅 build/ios 预存失败）、`go build .`、`go vet ./...`、`go test ./...` 全绿。
  注意：必须先构建前端——`main.go` 的 `//go:embed all:frontend/dist` 需要该目录存在。
- **README** 增加 Build/test/boundary gate 命令段（含已验证标注与 build/ios 说明）。
- **治理提案落盘**：`docs/current/PROPOSALS-2026-12-05/`（go.work 例外、CI 最小草案、
  外部运行时依赖说明、发布决策点、deepseek-desktop 归属、db-dev 归档 runbook、D6 审计报告）。
- **仍待授权/拍板**：切片 3–4（代码改动）、LICENSE/CHANGELOG/tag、CI 接入远程、
  freeOnline（未授权，未执行）。

## 5. 第五阶段补记（2026-12-06）：切片 2 + 风险清偿

### 切片 2 · 安全保存链（已完成）

结构（新增 4 个包，全部编译入用）：

```
internal/domain/save/      纯规则：Decide 四象限 + 配额 ExcessIDs + ValidID 路径穿越防护
                           + MillisFromID / SnapshotName（13 位毫秒 ID）+ IsDuplicate
internal/app/saveflow/     端口 Files / HistoryStore / IndexToucher + Service.Save/Write
internal/adapters/localfs/files.go     Files 端口实现（Read/Write，写前建父目录）
internal/adapters/localfs/history.go   HistoryStore 适配器（IO 归此，规则归 domain）
saveguard.go               改写为薄委托（doc 注释保持原文，绑定零 diff）
localhistory.go            DTO 保留在主包（json 契约不变），IO 委托 historyStore
ideservice.go              struct 增 save 字段；WriteFile 委托 saveflow；构造器两参
main.go                    cmd 装配：saveflow.New(localfs.Files{}, historyStore, index)
```

行为保持要点：历史快照**先于**写盘且失败不阻塞保存（`_ = Store`）；索引 touch 只在写盘
成功后发生；Save 的四种结局（磁盘未变→写、外部改动→拒、文件消失+空期望→写、
文件消失+非空期望→拒）全部由 `save.Decide` 承载。

**门禁首战立功**：初版在 `files.go` 加了 `var _ saveflow.Files = Files{}` 编译断言，
导致 adapter→app 导入，被 `TestBoundaryImportRules` 立即拦下。移除断言——adapter 满足
端口由 `main.go` 装配处的编译隐式证明，无需导入 app 包。这条真实违规证明门禁不是摆设。

测试新增：`save_history_test.go`（5 个特征测试，重构前对旧代码全绿）+ domain/save
（Decide 5 例、配额、穿越防护、ID 格式）+ app/saveflow（7 个：顺序、拒绝、四象限、
历史失败不阻塞、写失败、touch 时机、错误传播）。

验证：workspace 与 GOWORK=off 双模式 `go test ./...` 全绿（7 包）；`wails3 task check`
接线通过；`wails3 generate bindings` **零 diff**（方法 ID 与模型形状不变）。

### 风险清偿

| 风险 | 处置 | 结果 |
|---|---|---|
| 切片 2–4 未实施 | 实施切片 2（安全保存链） | ✅ 完成；切片 3（LSP 传输层）、4（Git 解析）仍待做 |
| Taskfile 未接门禁 | 新增 `check` 任务 = `go test ./...`（含 TestBoundary） | ✅ `wails3 task check` 退出码 0/非 0 |
| B5 未实测 | govulncheck + npm audit 实跑 | ✅ 定位为工具链问题（见 BASELINE §3.1）：1.27.4 下无漏洞，默认工具链 11 条 |
| gofmt 债 7 文件 | 全部 `gofmt -w` | ✅ `gofmt -l .` 空输出，16 行纯对齐 |
| wails3 不在 PATH | README 写明前置条件 | ✅ 文档化（未改环境） |
| SyncBridge/poetry-desktop 未登记 | **越界**：需改 workspace-orchestrator | ⛔ 仅提案，未执行 |
| go.work 27/28 计数 | 实测 28 条已确认 | ⛔ 修正需改 DECISIONS（只读范围） |
| 切片 3（LSP 传输层） | 实施 | ✅ 完成，见 §6 |
| 切片 4（Git 解析） | 实施 | ✅ 完成，见 §6 |

## 6. 第六阶段补记（2026-12-06）：切片 3 / 切片 4

### 切片 3 · LSP 传输层帧编解码

P6-D07 曾点名 `rpcMessage` / `readLSPBody` 是 `lspclient.go` 中唯一可独立的纯传输层，
并明确「不把 idea-editor 的 LSP 客户端代码搬进 host-sdk」。本次只做**包内分层**，
不上提到 L3：

```
internal/domain/lspframe/   ReadBody（Content-Length 头块 + 字节精确 body）
                            WriteFrame（头块 + body，flush 归调用方）
lspclient.go                readLSPBody / writeMessage 改为委托，调用点与既有测试不变
```

行为保持要点：Content-Length 按**字节**计数（非 rune）；容忍额外头（Content-Type）与裸 LF；
缺头/非数字/body 截断一律报错而非猜测；`ReadBody(nil)` 返回 EOF 不 panic；
连续两帧能精确切分。`WriteFrame` 不自带 flush，使请求与通知可共享一次 flush（原行为）。

新增测试 19 个：`lsp_frame_test.go`（12 个，cmd 级，经 LSPClient 走通）+
`internal/domain/lspframe/lspframe_test.go`（7 个，包级）。覆盖率 91.3%。

### 切片 4 · Git porcelain 解析

```
internal/domain/gitstatus/  Parse（-z 分隔 + 重命名/复制第二字段）
                            IsConflict（DD/AA/UU/AU/UA/DU/UD 七种）
gitstatus.go                parsePorcelain / isConflictStatus 改为委托；
                            GitFileChange DTO 与 json 契约留在传输包
```

行为保持要点：重命名/复制的原路径作为**第二个 NUL 字段**消费，不泄漏为独立条目；
空格与 unicode 路径不转义（-z 的意义所在）；短于 4 字节的条目跳过；
流被截断的 rename（末尾无原路径）不越界 panic。

新增测试 14 个：`gitstatus_test.go`（9 个）+ `internal/domain/gitstatus/gitstatus_test.go`（5 个）。
覆盖率 100%。

### 本轮验证（全部已验证）

| 检查 | 结果 |
|---|---|
| workspace / GOWORK=off `go build .` `go vet` `go test ./...` | ✅ 双模式全绿（10 包） |
| `wails3 task check` | ✅ exit 0 |
| `wails3 generate bindings` | ✅ 零 diff |
| `gofmt -l .` | ✅ CLEAN |
| 覆盖率 | 根包 10.0%（基线 10.4%，见 §3.2 口径说明）；新增 4 个 domain 包 91.3%–100% |

### 切片清单收尾状态

| # | 切片 | 状态 |
|---|---|---|
| 1 | 文件索引/监听 | ✅ 完成（§2） |
| 2 | 安全保存链 | ✅ 完成（§5） |
| 3 | LSP 传输层 | ✅ 完成（§6） |
| 4 | Git 解析 | ✅ 完成（§6） |
| 5 | runner / search / projectmodel | **暂不做**：三者无下游依赖，也无耦合压力；按「现有结构已满足边界就不搬迁」不迁移 |

## 7. 第七阶段补记（2026-12-06）：工具链钉版、计数修正、发布闭环

### 7.1 `toolchain go1.27.4`（B5 转绿）

`go.mod` 增加 `toolchain go1.27.4`，**未改 `go 1.26.0` 指令**（语言版本要求不变）。

| 检查 | 之前 | 之后 |
|---|---|---|
| GOWORK=off 解析的工具链 | go1.27.1（基础安装回落） | **go1.27.4** |
| `govulncheck ./...`（无任何环境变量） | 11 个标准库漏洞，exit 3 | **No vulnerabilities found，exit 0** |
| workspace 模式 | go1.27.4 | 不变 |

### 7.2 go.work 计数 27→28 修正

`go work edit -json` 与逐行枚举双重复核：`use` 列表实为 **28 条**（go.work 第 22–49 行）。
**路线图的 28 正确**，原 BASELINE 手工点数的 27 有误。

改动（workspace-orchestrator，本轮获授权修正事实性错误）：
- `BASELINE-2026-12-05.md`：结论句 27→28、§一标题、A1 行、变更记录 v1.1（+7/-3 行）
- `DECISIONS-2026-12-05.md`：D4 现状核对、F2 行、变更记录 v1.1（+5/-2 行）
- 结论：T3.5 验收「28→27」**成立**，无需改为「27→26」

> 过程教训：一次用 PowerShell `Get-Content -Raw | Set-Content` 改中文文件导致全文乱码 + BOM，
> 已用 `git checkout --` 完整恢复后改用 `edit` 工具重做。**中文文档禁用 PowerShell 管道改写。**

### 7.3 发布闭环

| 项 | 结果 |
|---|---|
| `LICENSE` | Apache-2.0 全文（11558 字节，与 litereport 的 SHA256 逐字节相同，非手写） |
| `NOTICE` | 第三方组件与许可清单（Go 依赖、前端依赖、运行时依赖 EPL-2.0 / GPLv2+CE） |
| `CHANGELOG.md` | Keep a Changelog 格式，含 `[0.1.0] - 2026-12-06` 与已知限制（build/ios、race、无 CI） |
| 提交 | `b2d0858`（48 文件，+3649/-581） |
| tag | `v0.1.0`（annotated） |

**tag 干净副本验证（`git worktree add --detach v0.1.0`，全部通过）**：
`npm ci` + `npm run build` → GOWORK=off `go build .` / `go vet ./...` / `go test ./...` /
`go test -run TestBoundary .` 全绿；LICENSE/NOTICE/CHANGELOG/internal/ 均在 tag 内容中。

### 7.4 仍未完成

- **CI 接入远程**：无远程仓库，草案在 `docs/current/PROPOSALS-2026-12-05/DRAFT-CI-MINIMAL-idea-editor.md`（决策点 2 已标记解决）
- **安装器/签名/更新通道**：`CHECKLIST-idea-editor-release-decision-points.md` 的 7 组决策点仍待拍板
- **D6 登记补录**（提案 4）：需改 `evolve-products.json` + P6 文档，本轮未授权
- **go.work 移出 idea-editor**（提案 1）：待 P3/T3.5 一并处理

- **边界门禁已实现**：`boundary_test.go`（根包），一条命令 `go test -run TestBoundary .`，
  覆盖 domain→app/adapters/wails/fsnotify/os/io/fs/os/exec 禁入、app→adapters/wails/fsnotify 禁入、
  adapter 互不导入、全模块零跨产品依赖（直连+传递）、go.mod 零 replace。
  匹配规则有双向单元用例（`TestViolationRules`），并以一次性探针实测「注入违规 → FAIL、
  移除 → PASS」（探针已清理）。已并入 `go test ./...`。
- **干净副本端到端验证通过**（temp 复制，排除 .git/node_modules/dist/bin/.task，零工作区写入）：
  先 `npm ci`+`npm run build`（49 包，lockfile 驱动），再 GOWORK=off `go build ./...`
  （仅 build/ios 预存失败）、`go build .`、`go vet ./...`、`go test ./...` 全绿。
  注意：必须先构建前端——`main.go` 的 `//go:embed all:frontend/dist` 需要该目录存在。
- **README** 增加 Build/test/boundary gate 命令段（含已验证标注与 build/ios 说明）。
- **治理提案落盘**：`docs/current/PROPOSALS-2026-12-05/`（go.work 例外、CI 最小草案、
  外部运行时依赖说明、发布决策点、deepseek-desktop 归属、db-dev 归档 runbook、D6 审计报告）。
- **仍待授权/拍板**：切片 2–4（代码改动，超出本阶段可写范围）、Taskfile 接线门禁（构建配置文件）、
  LICENSE/CHANGELOG/tag、CI 接入远程、freeOnline（未授权，未执行）。
