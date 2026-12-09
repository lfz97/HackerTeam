## Environment
- Repo lives on WSL2-mounted NTFS (`/mnt/d/`) — run `git config --global --add safe.directory "/mnt/d/code/my/HackerTeam"` before any git commands (use the actual checkout path if it moves again)
- `git` commands via Bash tool fail with "dubious ownership" without the safe.directory fix above
- `.go` files 多为 CRLF（Windows），但较新的文件是 LF（如 `tools/functions/jsonmapper.go`）；`.md` 文件 LF。CRLF 文件 `Edit` 工具会失败→用 `python3 -c "..."` via Bash；Python 编辑须按文件探测行尾（`splitlines(keepends=True)` + 检测 `\r\n`），勿假设全 CRLF
- `sed -i` fails with "Operation not permitted" on NTFS — write to `/tmp` and `cp` back, or use Python for in-place edits
- CRLF-safe edit for `.go` files: `python3 -c "import pathlib; p=pathlib.Path('file.go'); c=p.read_text(); c=c.replace('OLD','NEW'); p.write_text(c)"`

## Build & Run
- `go build -ldflags "-s -w" -o HackerTeam ./cmd` — build for current platform（根目录无 main.go，入口在 cmd/；`go build ./cmd` 不带 -o 会因输出名与目录冲突失败）
- `go run ./cmd` — run directly (auto-loads config from `<cwd>/.HackerTeam/`)
- `go vet ./...` — static analysis (passes clean)
- `make` / `./build.sh` / `build.ps1` — release builds into `release/HackerTeam` (same `-s -w` ldflags)
- **Tests** — `go test ./...` is part of the gate alongside `go vet ./...` and `go build ./cmd`. Coverage is concentrated on agent topology, skill bootstrap, and TUI layout/collapse invariants; engine internals still rely on integration smoke runs
- `go mod tidy` — sync dependencies after adding/removing imports
- **CGO required** — `service/engine/memory/sqlite` depends on `mattn/go-sqlite3`. Cross-compilation no longer supported; build natively on each platform.
- Go module: `HackerTeam` (Go 1.26.4)

## Architecture
- Two-role AI pentesting platform: **Operator** is the only agent that talks to the user; it owns the engagement end to end and executes the work itself (shell, evidence, attack chain, report, memory, `todo_write`). **Worker** is a stateless, single-use assistant spawned through `start_task_run` for breadth or parallel work. Both are built by the same `agentSpec`/`buildAgent` path in `service/engine/members.go` — same model params, builtin tools, shared localexec toolset, skill repo, and compaction settings; they differ only in prompt, `extraTools`, status-bar flags, and memory preload.
- Delegation is pull-based, not a dispatch loop: Operator calls `start_task_run` (`async` default, `sync` when the next decision depends on it), keeps working, then collects with `wait_task_run` / `get_task_run` / `read_task_run_transcript` / `cancel_task_run`. Worker output is authoritative only in files (`TASK-<id>_result.json`, `TASK-<id>_<time>_<type>_result.md`, `TASK-<id>_<time>_raw/`) because the run `result` is head-truncated (~4000 chars).
- Workers cannot see the conversation, memory, todo list, or any file not named in the brief, and they cannot delegate. Interactive sessions (ssh, msfconsole, reverse shells) stay with Operator. Do not give Worker `todo_write`, memory tools, or taskrun tools — that would turn a disposable execution unit into a second planner with its own state.
- Worker discipline is enforced by concrete behaviors, not tool names: `worker.md` has per-task-type sections (recon never sends payloads; scanning never exploits; verification never expands scope). Forbidding a tool name alone is bypassed by doing the same manual work with the same payloads.
- Shared consensus system in `service/engine/prompts/common/` (embedded via `//go:embed prompts/*` in `service/engine/bootstrap.go`): `vuln_consensus.md` (vulnerability definition + severity rating by technical impact, no CVSS), `output_consensus.md` (output format, raw tool output preservation, vulnerability structured block format for PoC script generation), `command_execution.md` (source of `{{COMMAND_EXECUTION}}` — OS-aware command selection rules), `env.md` (source of `{{ENV}}` — resolved in `buildPrompts()` in `bootstrap.go`)
- TUI built with `charm.land/bubbletea/v2` + `charm.land/bubbles/v2` + `charm.land/lipgloss/v2` (pull-rendered: TUI polls engine state via `tea.Tick` chain, no direct engine→UI calls)
- **Startup (sync boot)**: `cmd/main.go` → `boot.Boot()`: `engine.GetEngineService` → `e.Init()`（同步：`Check()` 环境检查 + `flush()` 装配 + 可观测启动）→ `tui.NewTui(e).Run()`. `Init` 失败时 `Boot` 把 error 返回给 `main()`（stderr + exit 1），此时 TUI 尚未启动；首次启动无配置时 `Init` 置 `BootConfigNeeded` 并返回 nil，TUI 经 pull 链看到 `config` 态打开配置页，`ApplyFirstStartupConfig` 写配置后重新 `flush()`，成功才置 `ready`；这一步失败走 `setFatal`（运行期唯一 fatal 来源，TUI 渲染后等任意键退出）。
- **UI**: borderless two-column welcome banner on startup (v3 logo + brand title on left, system info on right, resize-aware) + message viewport + todo bar + notice/hint bar + input row. Slash-command popup (centered rounded box, opened by typing `/`, filtered as you type, ↑/↓ + enter to complete, Esc dismisses); items from builtin `slashRegistry` + engine `SkillItemsJSON`.
- Agent framework: `trpc.group/trpc-go/trpc-agent-go`, MCP: `trpc.group/trpc-go/trpc-mcp-go`
- LLM backends: OpenAI-compatible API or Anthropic native SDK
- Config auto-generated at first run: `<binary-dir>/.HackerTeam/HackerTeam.yaml`
- `observability` 配置段（Langfuse trace 上报，默认 `enabled: false`）：`service`(仅 "langfuse")/`host`(host:port 无 scheme)/`public`/`secret`/`insecure`/`enabled`；留空字段回落 `LANGFUSE_PUBLIC_KEY`/`LANGFUSE_SECRET_KEY`/`LANGFUSE_HOST` 环境变量；启用后对话内容（含渗透测试操作与输出）会上报 Langfuse，建议只用自部署实例；本段改动需重启进程生效
- MCP servers declared in config: `http_mcp`（sse/streamable_http）与 `stdin_mcp`（stdio）两个列表，`enabled` 开关控制；`name` 必须唯一（决定工具前缀 `{name}_{toolName}`，缺省时分配 `mcp_N` 默认名）；每个可配 `timeout` 字段（单位/秒，`<=0` 落默认值 `defaultMCPTimeout = 2min`）——框架把超时包在**每次 CallTool 上**（不是连接超时），长分析型调用务必调大；启用的 server 挂载给 Operator 与 Worker，同一实例跨 agent 共享
- TUI colors defined in `service/tui/styles.go` (Charmtone palette)
- `/new`, `/clear`, `/resume`, `/goal`, `/exit`, `ESC` — built-in TUI commands（`/flush` 已移除；每轮 run 由工厂 `reload()` 重载配置/技能/MCP工具集，内置工具与共享 localexec 常驻、跨轮复用）
- Agent prompts embedded via `//go:embed prompts/*` in `service/engine/bootstrap.go` (`PromptFiles`) and `service/engine/session/summarizer.go` (`promptFiles`, `prompt/*` prefix)
- Adding a new shared consensus prompt pattern: 1) create `service/engine/prompts/common/<name>.md`, 2) add field in `Engine` struct (`service/engine/engineCore.go`) + load in `buildPrompts()` in `bootstrap.go` (follow `VulnConsensusPrompt` pattern), 3) add `{{<NAME>}}` replacement in `assemblePrompt()` in `members.go`, 4) add `{{<NAME>}}` placeholder to each agent prompt `.md` file
- `{{OUTPUTDIR}}` / `{{SPILLDIR}}` are replaced in `assemblePrompt()` (`members.go`, agent prompts) and `buildPrompts()` (`assemble.go`, `env.md`) — agent prompts get the absolute output root and the tool-output spill dir (`<ExeDir>/output/tool-outputs`, 与 localexec `deliverSpilled` 实际落盘一致), never a literal. `env.md` receives them through `{{ENV}}` as well.
- Adding an agent: 1) create `service/engine/prompts/agents/<name>.md` with the shared `{{ENV}}`/`{{COMMAND_EXECUTION}}`/`{{VULN_CONSENSUS}}`/`{{OUTPUT_CONSENSUS}}` placeholders you need; 2) add a constructor in `members.go` returning `buildAgent(agentSpec{...})` and set `extraTools`/status flags/memory preload there; 3) register it with `runner.WithAgentFactory(<name>, ...)` in `init.go` so `start_task_run` can resolve it. Do not fork the assembly path — every agent must stay the same implementation with different permissions.

## Directory Map
- `cmd/main.go` — entry point → `boot.Boot()`
- `boot/boot.go` — startup orchestration: `GetEngineService` → `Init()` (sync, returns error) → `tui.NewTui(e).Run()`
- `service/engine/` — Engine core (refactored from `global/` + `bootstrap/` + `handler/` + `config/` + `models/` + `session/` + `memory/` + `functionTools/` + `toolsets/`)
  - `engineCore.go` — `Engine` struct (all state: config pointer, runner, session, memory, single `SkillsFolderPath`, prompt strings), `PromptFiles`/`ToolSkills` are embedded in `bootstrap.go` (`//go:embed prompts/*` + `skillsTemplates/*`), `GetEngineService()`, `Init()`/`flush()`/`Shutdown()`, `NewConversation()`（清记录 → 写 `/new` → 换 session → 发通知）/`ClearRecords()`/`StartGoal()`, `randomStartID()`, `startupInfoLines()`
  - `init.go` — `newRunner()` (Operator factory + `runner.WithAgentFactory("Worker", ...)` + in-process taskrun service), `reload()` (per-run rebuild inside the Operator factory: 重载配置/MCP/技能并重建 Worker 且原子发布；不碰 session service), `refreshMCPFromConfig()` (MCP工具集增量 Close+重建), `LoadConfig()`
  - `bootstrap.go` — `Check()` startup environment pass (config/log/session/memory/inspect assets), `BootEnv`, `checkSkillsFolder()` (single `Skills/` dir, whole-tree copy via `makeSkillsWritable()`), `builtinAssets()` (内置工具 + single shared localexec toolset, 启动时建一次跨轮常驻), `redirectFrameworkLog()`, `toolOutputDir()`（`{{SPILLDIR}}` 的落盘目录）
  - `members.go` — `agentSpec` + `buildAgent()` (the single assembly path), `initOperator()`/`initWorker()`, `setAgent()` (model selection by APIType), `assemblePrompt()` (all placeholders incl. `{{OUTPUTDIR}}`)
  - `flight.go` — `[IN-FLIGHT]` summary of background task runs appended to Operator model requests (not TUI). prompt 侧由 operator.md 的 `# Status Block` 段集中说明四类注入（[STATUS]/[TODO]/[MEMORY]/[IN-FLIGHT]）的含义与性质（每次调用重生成、不进 session 历史），Memory/Planning 等段落只交叉引用——新增注入项时 Status Block 段与对应段落各加一行。
  - `status.go` — per-request status bar: base time/CWD/memory for both agents; todo / memory / in-flight sections only for Operator (`agentSpec` flags). Memory recall is stateless dual-channel: full current user input + last five sentences across current-turn reasoning, five results per channel, ID deduplication with user priority, per-channel relative scores, full untruncated memory bodies.
  - `engineRun.go` — `turn()` 单轮驱动（`SubmitInput` 占坑后 goroutine 执行、3 次预算 + 3s 可中断退避重试）+ `agentRunOnce` 事件流消费（emitChoice 全 Choices 转发进消息日志）
  - `uistate.go` — UI read contract only: wire schema + pull getters (Version/Records/RunStateJSON/NoticeJSON/FirstStartupJSON/StartupInfo/SkillItemsJSON) + SubmitInput/Interrupt
  - `engineState.go` — internal write side of observable state (record writes / emitChoice / slot setters) + turn lifecycle (`tryClaimRunning`/`endTurn`) + retry locked wrappers; paired with uistate.go, all guarded by e.mu
  - `view.go` — view 工具引擎侧：AfterTool 回调（读压缩临时文件 → role=user 消息）+ steer 投递 + 名额记账（移植 HyperBot）
  - `config/` — `config.go` (Config struct + `LoadConfig`), `config.yaml` (checked-in sample user config), `mcp.go` (HttpMCP/StdinMCP 配置结构体), `observability.go` (Observability 配置结构体), `template.go` (YAML template via `//go:embed`，含 `http_mcp`/`stdin_mcp`/`observability` 示例段)
  - `observability/` — `observability.go` (ObserverService 接口 + 工厂) + `langfuse.go` (Langfuse trace 启停/收尾，含 otel.SetErrorHandler 导流与 5s 超时 Stop)
  - `memory/sqlite.go` — SQLite memory service factory (no extractor; explicit memory tools only)
  - `session/` — summarizer, session service, prompt embedding (`prompt/*`)
  - `models/` — LLM provider constructors (OpenAI, Anthropic SDK wrappers)
  - `prompts/agents/` + `prompts/common/` — `operator.md` / `worker.md` + shared consensus prompts (embedded)
  - `skillsTemplates/Skills/` — embedded skill presets，与运行时 `Skills/` 同构：仅 `pentest-tools` 占位模板；知识型 skill 由用户添加
  - `tools/functions/` — Custom Go function tools（`jsonmapper.go`：`Mappers` 接口 + `InjectMapper` 注册本包工具的渲染字段表，工具名用常量）
  - `tools/parammapper.go` — `ParamMapper{Name,In,Out}` + `Mappers` 具体切片 + `GetParamMapper()`（聚合各工具包的 `InjectMapper`）
  - `tools/toolsets/localexec/` — LocalExec toolset（command execution subsystem；`Close()` 先 kill 未结束命令再清注册表；`mapper.go` 自注册同形 `Mappers` 接口 + `InjectMapper`，工具名常量、带前缀名构造）
  - `tools/toolsets/mcp.go` — MCP ToolSet wrappers (`HttpMCP()`/`StdinMCP()`：`WithName` 决定工具前缀、`WithSessionReconnect(3)`、单次调用超时配置化默认 2min、`friendlyToolSet` 装饰器把超时错误改写成带时长与出路的文本——框架把 `context deadline exceeded` 原文回给模型只会引来无意义重试，改框架文本不可行（远端 pinned 依赖无 replace），装饰器是唯一拦截点)
- `service/tui/` — bubbletea TUI (pull-rendered, same layout as HyperBot v3): `tui.go` (model/update/view 生命周期), `pull.go` (tea.Tick 拉取链), `frame.go` (applyFrame 帧落地), `render.go` (消息日志重放渲染 + boundaryViews 边界记录分发表), `toolview.go`/`toolview_code.go` (工具块展开态：参数/结果/diff/代码块渲染), `slash.go`/`slashpopup.go` (内置命令注册表与补全浮层), `resumelist.go` (/resume 浮层), `configpage.go` (首次启动配置页), `todo.go` (TodoBar 从 records 解析 todo_write，渲染左竖线对齐的 `Tasks` 进度头与分层状态行), `collapse.go` (思考/工具块折叠、块行号索引与点击命中), `engine.go` (EngineView 接口), `handler.go` (按键), `banner.go` (欢迎盒), `bottom.go`/`spinner.go`/`styles.go` (状态消息宽度感知折行)

## Dependencies
- `trpc-agent-go` v1.12.0 — main agent framework (no fork/replace; formal tag containing #2501 fix)
- `trpc-mcp-go` v0.0.18 — MCP SDK（仅用于日志重定向，无 MCP 工具集）
- `charm.land/bubbletea/v2` v2.1.0 + `charm.land/bubbles/v2` v2.2.1 + `charm.land/lipgloss/v2` v2.0.6 — bubbletea v2 TUI（Elm 架构、pull 渲染链）
- `charm.land/glamour/v2` v2.0.1 — Markdown → ANSI renderer（crush-style StyleConfig in `render.go`；bubbletea 原生消费 ANSI，无标签转换层）
- `anthropic-sdk-go` v1.66.0
- `uniseg` v0.4.7 (`github.com/rivo/uniseg`) — UAX #29 文本断句，为 reasoning 检索 query 取尾部完整句

## Skill System
- External security tools (nmap, nuclei, sqlmap, etc.) are integrated as knowledge-only skills via `trpc-agent-go`'s built-in skill system — NOT as function tools
- Skills use `llmagent.WithSkillToolProfile(llmagent.SkillToolProfileKnowledgeOnly)` — injected into system prompt, execution still via LocalExec
- Skills live in one shared directory: `.HackerTeam/Skills/` — Operator and Worker read the same index; there is no per-role split anymore
- Embedded skill presets: `service/engine/skillsTemplates/Skills/` — same layout as the runtime folder. On first start `checkSkillsFolder()` copies the whole tree into `.HackerTeam/Skills/` (installed once; an existing folder is never repopulated) and `makeSkillsWritable()` fixes the read-only embed permissions. The only preset is a `pentest-tools` placeholder (`SKILL.md.template`, rename to `SKILL.md` and fill in your tool inventory); knowledge skills are user-supplied
- Skill repos re-created automatically on every turn — `reload()` builds one `skill.NewFSRepository(e.SkillsFolderPath)` and `buildAgent()` hands the same repo to both Operator and Worker (no `/flush` needed)

## Terminology
- "Planner" in trpc-agent-go = `planner.Planner` interface (agent-level request/response hooks: `BuildPlanningInstruction` + `ProcessPlanningResponse`). Mounted via `llmagent.WithPlanner()`, NOT a tool. Builtin planner just sets `ReasoningEffort`/`ThinkingEnabled`/`ThinkingTokens` on model request — equivalent to manual config, no prompt injection. React planner injects `/*PLANNING*/`/`/*ACTION*/`/`/*FINAL_ANSWER*/` tags + prevents premature `Done=true` via response post-processing.
- "Planner" as an agent = a separate LLMAgent invoked through `start_task_run` for structured plans. Architecturally different from `WithPlanner()`. Currently NOT used — Operator's own prompt handles planning; a separate planner agent adds a round-trip without benefit.

## Agent Framework Gotchas
- **Langfuse 可观测性（`service/engine/observability/`）** — `ObserverService` 接口 + langfuse 实现，装在 `Engine.Init`（flush 之后、setBootState 之前）。三条硬约束：① **`langfuse.Start` 每进程只能调一次**——框架对已存在的 SDK provider 走 `RegisterSpanProcessor` 追加分支，二次调用所有 span 双份导出，所以刻意不进 `flush()` 重建链（改配置需重启）；② **`otel.SetErrorHandler` 必须设**（`langfuse.go` Start 里已设）——OTel 默认错误 handler 自建 `log.New(os.Stderr)`，bootstrap 的 `stdlog.SetOutput` 重定向拦不住它，alt-screen 下后台导出持续失败会撕碎 TUI，已导流进框架 `log.Default`（= HackerTeam.log）；③ **`Stop` 自带 5s 超时**——收尾是同步上传（OTLP client 10s 请求超时 × retry 退避），无 deadline 会挂住 `/exit`；且 ctx 必须新鲜，不能传已取消的 turn ctx。`Shutdown` 里 ob 排在 taskService/runner/MCP/localexec 之后（在跑 Worker 的 span 先 End，尾批 flush 才完整）。Init 三分支各推一条 notice：未知 service → warning、Start 失败 → warning（软失败只告警，观测后端不可用不阻断会话）、成功 → success（注意 `Start` 成功 ≠ 后端可达，启动路径无网络 I/O，导出失败只进 HackerTeam.log）。yaml 非空字段转 `Option`、框架内部先读 env 再应用 opts——"yaml 优先、env 兜底"无需合并逻辑。
- Operator executes directly; it is not a dispatcher. `start_task_run` is pull-based and parallel-safe: multiple Workers can run concurrently in isolated child sessions, but they share the Operator's LocalExec job table, so concurrent shell work must not fight over the same interactive session. Interactive sessions stay with Operator.
- `LocalExec` blocks up to 20s — it returns status/exit code/output inline if the command finishes within that window, otherwise switches it to background execution and returns the job id; agents then use `command_status` / `command_output` / `command_intervene` / `command_kill`. The old `submit_command` + mandatory-poll workflow is gone
- **One localexec Manager for the whole instance** — `builtinAssets()` builds a single `execToolSet`, and both Operator and Worker mount the same instance. Jobs started by a Worker remain visible to Operator. `Close()` kills every unfinished command and clears the registry on exit. Do not create a Manager per agent: that would split the job table and orphan Worker-launched processes.
- **Toolset 生命周期二分：常驻 vs 每轮刷新** — `builtinTools`（文件/日期工具）与 `execToolSet`（共享 localexec）启动时创建，每轮 run 挂到新建的 agent 上，不刷新；`mcpToolsets` 每轮 run 在 `reload()` 里 Close 上一轮实例→按最新配置重建（配置改动下轮即生效）。框架**不会**调用 `ToolSet.Close()`（所有权在调用方），退出回收在 `Engine.Shutdown()` 显式执行
- **MCP 共享实例 = 每 server 全进程一个子进程** — stdio 传输点对点，框架不去重：每个 `NewMCPToolSet` 实例各起一个子进程且无人回收。HackerTeam 的做法是同一实例共享挂载给 Operator 与 Worker（`WithToolSets` 不转移所有权，合法），配合每轮 Close+重建与退出 Close，进程数恒定为"启用的 server 数"
- **挂载组装禁止 append 到共享列表** — 给 agent 挂工具/工具集时一律 `make`+`append` 拷入私有 slice，共享清单（`builtinTools` 等）只作 append 的来源。以共享 slice 为目的地的 `append` 在 cap 有余量时会原地写底层数组，造成跨轮/跨 agent 别名改写（无报错、race detector 不报）
- **Worker 的构造收敛在 `reload()` 单 goroutine** — `runner.WithAgentFactory("Worker", ...)` 每次 run 都会调用工厂且不做缓存，所以工厂里只读 `atomic.Pointer`；Worker 实例只在 `reload()` 里构造并原子发布，避免与字段写入并发。
- **`models.Openai()` / `models.Anthropic()` are canonical model constructors** — `service/engine/session/summarizer.go` and `setAgent()` use these two functions. They handle DeepSeek variant detection, reasoning backfill, and API auth. When creating a new model instance from config, call these instead of manually assembling options.
- **ANSI is consumed natively** — bubbletea's renderer is an ANSI consumer; no tag conversion needed. 工具行等 compact 输出用 `ansi.Strip` 压平（见 styles.go 的 compactLine）后再上色，避免 PTY 输出的转义码串色。
- **Tool response content must be skipped in content rendering** — Both stream and non-stream content paths check `Role != "tool"` to prevent tool JSON from leaking through the main content renderer.
- **Multi-tool results handled in `engineRun.go`** — Framework merges parallel tool results into a single `tool.response` event with N Choices. `agentRunOnce` detects `ObjectTypeToolResponse` and iterates ALL Choices.
- **Glamour markdown rendering** — 引擎不 import glamour：streaming choice 以 `emitChoice` 透传进消息日志（delta/message 记录），TUI 的 `render.go` 在重放时渲染（crush StyleConfig + `glamourTailPad` 剥行尾填充 + 补行尾 reset）。摘要提示走 `AppendSummary`（summarySink 小接口），不走 PrintToMsgView。
- **思考/工具块默认折叠（`collapse.go`）** — `composeView` 产出 `[]viewBlock`（可折叠块带稳定 ID：思考 `think:<记录序号>`、流式尾段 `tail:think`、工具 `tool:<消费缓冲的结果记录序号>`），`composeBlocks` join 时算出块首行号 `blockSpan` 随 `frameMsg` 回事件循环；左键点击头部行（`mouseClickHandler` 用屏幕行 + `vp.YOffset()` 反查）切换展开态并设滚动锚，下一帧把块头钉回点击行。三条不变量：① 折叠态每行必须按本轮宽度截断——折叠行不折行，终端视觉换行会让整屏行号错位，点击命中错块；② 展开状态是唯一「事件循环写、pull goroutine 读」的 model 状态（`expandState` 互斥锁 + 单调版本号，帧记录重组起点版本供锚点判新旧）；流式尾段清理只能放 `applyFrame` 的迁移检测，放进 compose 重放路径会被历史记录反复触发、抹掉用户刚点开的展开；③ `/new` 由引擎 `NewConversation()` 原子完成清记录 + `/new` 记录 + session 重置 + 通知，TUI 只负责成功后 `resetExpand()`；`/clear`、`/resume` 成功换历史后同样 `resetExpand()`；running 拒绝时历史与展开态都保持原样。
- **`show_reasoning` config** — `config.Model.ShowReasoning` (`yaml:"show_reasoning"`) controls reasoning/thinking display. Default `true` (template default). Affects both stream and non-stream paths.
- **`vision` config** — `config.Model.Vision`（`yaml:"vision"`，默认 `false`）：仅多模态模型开启；为 true 时 Operator 注册 `view_image` 工具（Worker 不注册），模型可按路径读取本地图片（原始 ≤32MB，自动压缩到 base64 ≤2MB、长边 ≤2000），图片经 steer 队列作为 user 消息送回同一轮 run。
- **`maxtokens` config must stay set** — `config.Model.MaxTokens` (`yaml:"maxtokens"`, default 25600; safe for Claude 4.x floor 32k and DeepSeek 64k — Claude 3.5 and older cap at 8192, lower it if using those). If unset the framework falls back to 4096 (DeepSeek API default / Anthropic adapter hardcode), large tool-call JSON (write_file content, heredoc commands) hits `finish_reason=length` mid-arguments, and `WithToolCallArgumentsJSONRepairEnabled(true)` then silently "repairs" the truncated JSON into incomplete params. Root-cause analysis: `docs/tool-call-args-truncation.md`
- **工具消息渲染（TUI toolview + parammapper）** — 引擎不做工具消息渲染：`agentRunOnce` 经 `emitChoice` 把 delta/message 记录透传进消息日志，TUI 的 `render.go` 在重放时用 `toolview.go` 渲染工具块（折叠态 = `▸ 工具名 参数摘要` 单行；展开态 = 参数区/结果区/diff/代码块，chroma `hackerteam` 主题）。字段提取：`tools.GetParamMapper()` 聚合各工具包自注册的 `InjectMapper`（`functionTools`/`localexec` 各自定义同形 `Mappers` 接口，`*tools.Mappers` 结构化满足；`tools`→两包均无环）；`orderedKeys` 按注册顺序展示，数字键按数值升序在前、附加键（Note/Truncated/TotalMatches 等）字典序在后。
- **框架工具名前缀** — localexec 的 toolset `Name()` 返回空串，框架不加前缀，工具运行时名就是裸的 `command_run`/`command_status`/`command_output`/`command_intervene`/`command_kill`（小写 snake_case）。MCP 工具带 `{name}_{toolName}` 前缀（`name` 缺省分配 `mcp_N`）。mapper 须用运行时名注册；新增 toolset 工具的字段映射记得与实际名一致。
- **加新工具的字段映射** — 在所属工具包写 `InjectMapper(m Mappers)`（或加入既有），`m.AddMapping(<实际名>, In字段路径, Out字段路径)`；若引入新工具包，在 `tools/parammapper.go` 的 `GetParamMapper()` 加一行调用其 `InjectMapper`（注意无环：工具包不得反向 import `tools`）。
- **框架内置工具（todo_write，Operator 专属）** — 来自框架（`tool/todo`），封装在 `tools/functions/todo.go`：任务清单写进 session state（`temp:todos[:branch]`，按 invocation branch 分键隔离，Worker 的 child session 不会覆盖 Operator 的计划）；**只挂给 Operator**——在 `initOperator`（`members.go`）的 `extraTools` 里单独 append，刻意不放进 `initBuiltinTools()` 的共享 `builtinTools`；使用说明由 `{{TODO_PROMPT}}` 占位符注入 `prompts/agents/operator.md`，内容取 `todo.DefaultToolPrompt`（`assemblePrompt` 替换，随框架版本走，不硬编码）。渲染字段在 `jsonmapper.go` 用常量 `todoWriteToolName` 注册，只显示 `message`（避免整份清单 JSON 刷屏）。**注意**：`await_user_reply`（`tool/awaitreply`）未启用——Worker 是一次性 child session，不能向用户追问；brief 不完整时它返回 `needs_input`，由 Operator 决定补料还是自己接手。
- **view_image 工具：图片走 steer 队列，不走 tool 消息（移植 HyperBot eccdb51）** — Chat Completions 的 tool 结果只能是字符串，图片 `ContentParts` 会被适配器整条丢弃，所以图片不能挂在 `role=tool` 上。三段分工：① 工具本体 `tools/functions/view.go` + `imagecompress.go` 只校验（stat / 32MB 硬上限 / 40MP 像素护栏 / `h2non/filetype` 魔数探测，后缀不参与判断）+ 压缩（长边 ≤2000、JPEG q80，base64 超 2MB 按 0.75 缩尺寸重试），压缩版写临时文件，返回 `path`/`format`/`file`/`note`，失败直接返回 error；② `engine/view.go` 的 `viewSteerAfterTool` 读临时文件（**读完即删**，原文件不动），包成一条 `role=user` 消息（正文 `ViewMarkerPrefix + "1 image"` 标记，保证事件可持久化），经 `enqueueViewImage` → `runner.EnqueueUserMessage` 排进**同一 requestID 的 run**；读文件/入队失败用 `ViewImageUndelivered` 替换工具结果，不让模型误以为看过图；③ 限额与请求视图裁剪：`model.max_view_images`（默认 100，0 = 不限制）既限制单轮 `viewSteer` 投递数（到顶后图片不入队、失败退款），又在 `beforeModelStatus` 的 BeforeModel 回调里用 `trimViewImages` 把整个请求视图裁到上限（保留最新 N 张，丢弃的图片 part 换成占位文本），防止跨轮累积超过 provider 的 data-uri 上限（该限制按整个 request 计）。框架在本轮全部 tool 结果落盘之后、下一次模型请求之前插入，结构固定 `assistant(tool_calls) → tool → user(image)`，**不新起 run**（生命周期/落盘/重试边界归框架）。⚠️ 工具必须是框架可执行的 `CallableTool`：嵌入 `tool.Tool` 接口不提升 `Call` 方法（HyperBot 踩过，运行时 unsupported tool type 而声明/拓扑断言全正常），`TestViewToolIsCallableThroughFramework` 经框架入口真调防回归。⚠️ **DeepSeek 变体默认丢图片**：`setAgent` 在 vision 开启时对主模型追加 `WithTextOnlyMessageContent(false)`；摘要器不加（摘要输入本就纯文本，框架 `summaryMessageText` 不取非文本 part）。配套：① 注入的 user 消息整条不进 UI 记录（`engineState.go` 的 `isHiddenUserRecord`：`emitChoice`（运行时事件）与 `replayEvent`（/resume 重放）是仅有的两条 records 入口，都先过这条判定——它是引擎插入的输入而不是用户说的话，既不能画成 user 块，也不能把图片字节写进 records；只认「user 角色 + `IsViewMarker`」一种组合，将来加别的引擎注入消息在这里扩）；② 记忆召回跳过标记消息（status.go `buildMemoryQueries`）。已知取舍：并行 view_image 产生 `tool×N → user×N`（OpenAI 允许连续同角色消息，Anthropic/Gemini 兼容网关不保证）；图片 base64 落盘 SQLite session 并随每轮请求重发，直到被摘要覆盖；**本仓无 clampMaxTokens，故未做图片 token 估算**——将来移植 clamp 时需连同 HyperBot 的 `countImageTokens` 一起移。
- **embedFS case sensitivity** — `//go:embed` + `ReadFile` paths are case-sensitive on Linux. Always match exact file name case between `go:embed` glob patterns and `ReadFile` calls.
- **Agent status bar (BeforeModel callback)** — `setBeforeModelStatusCallback()`（`service/engine/members.go`）在每次 LLM 调用时向请求**末尾** append 一条 system 状态栏（TIMENOW/CWD/MEMORY）。三条不可违反的设计约束：① 必须 append 到**尾部**而非 prepend——状态栏内容每次调用都变，放头部会破坏服务端自动前缀缓存（实测：尾部 95-99% 命中 vs 头部 0）；② 必须配套 `openai.WithOptimizeForCache(false)`（`service/engine/models/openai.go`）——否则框架的 `optimizeMessagesForCache` 会把尾部 system 重排到头部，缓存收益失效；③ `{{DATE}}`/`{{CWD}}` 占位符已从 `env.md`/`init.go` 移除（与状态栏重叠）。状态栏不进 session（仅存在于当次请求副本），不污染摘要/压缩。详见 `docs/agent-time-awareness-callbacks.md`。**Todo 注入**：同一 callback 还会追加 `functionTools.TodoStatusBar(ctx)`——经 `agent.InvocationFromContext(ctx)` 取回 invocation（BeforeModel 的 ctx 由框架 `llmflow.go` `withInvocationContextIfMissing` 兜底携带），用框架公开的 `todo.GetTodos(inv.Session, inv.Branch)` 读清单（与 todo_write 同 key `temp:todos[:branch]`），渲染成单行紧凑摘要（`[TODO] ◐ 进行中 | ☐ 待办... (N done)`，pending 最多 8 条、单条 80 rune 截断）。无清单返回空串不追加。清单变化只影响尾部消息不破坏前缀缓存；todo_write 写入后同轮下一跳请求即生效，上下文压缩只裁历史不动 session state，清单不丢。
- **输入提交与运行态** — 没有输入 channel：TUI 的 enter 直接调 `Engine.SubmitInput(line)`（`uistate.go`），成功才清空输入框，失败（运行中/空输入）保留内容。`SubmitInput` 占坑（`tryClaimRunning`）后 `go e.turn(line, reqID)`，运行态 `runState.Running` 由 `tryClaimRunning`/`endTurn` 维护并经 pull 帧驱动 spinner；`Interrupt()` 只置 `cancelRequested` + `Runner.Cancel(curRequestID)`，不在 UI 线程等待。后续扩展（如 Worker 完成事件回推）应在引擎侧加事件源，而不是恢复输入 channel。
- **`model/anthropic` 是独立子模块，须与根模块分开升级** — go.mod 里 `trpc.group/trpc-go/trpc-agent-go/model/anthropic` 单独锁版本，升级根模块不会带上子模块修复。2026-08 踩坑：根模块升到修复 commit、子模块仍锁 v1.11.2（不含 #2501 修复），无参 MCP 工具序列化为 `"properties":null`，DeepSeek anthropic 端点报 400。现锁 `v1.12.0` 正式版（含 #2501 修复）

## Manual Memory (SQLite)

Persistent long-term memory using SQLite. No background extractor — every write is an explicit tool call by Operator (search-before-store, on-the-spot writes, in-place maintenance). Operator is the sole memory manager — Worker does NOT get memory tools. (Mirrors HyperBot PR #12.)

### Architecture
- `service/engine/memory/sqlite.go` — factory: creates `memorysqlite.Service` with `WithSoftDelete` + `WithMemoryLimit(100000)` + `WithToolEnabled(memory.DeleteToolName, true)`. No extractor. Agentic mode: `enabledTools` is the exposure gate — framework default set is add/update/search/load; Delete needs the explicit enable; `memory_clear` is not in the set (dangerous op).
- `service/engine/engineCore.go` — `SqliteMemoryService *memorysqlite.Service` field on `Engine` struct
- `service/engine/bootstrap.go` — `Check()` calls `memory.NewSQLiteMemoryService(filepath.Join(env.ConfigFolderPath, memoryDBFileName))` and carries it on `BootEnv`; `absorb()` copies it onto `Engine`.
- `service/engine/members.go` — `initOperator()` appends `SqliteMemoryService.Tools()` (exposes `memory_search`/`memory_load`/`memory_add`/`memory_update` to Operator only) and sets `WithPreloadMemory(10)`. Worker does NOT get memory tools — only Operator manages memory.
- `service/engine/prompts/agents/operator.md` — `# Memory` section defines memory behavior: search-before-store, on-the-spot writes, in-place maintenance, subject+alias+timestamp discipline

### Operator considerations
- Operator is the sole memory manager — all memory creation, update, and deletion happens through its explicit tool calls
- Worker benefits indirectly — Operator can reference past operations and store useful patterns discovered during pentest
- No background extraction — memory exists only where Operator explicitly wrote it; stale entries are corrected/deleted on the spot when they surface in the [MEMORY] preload or a search

### Gotchas
- `SqliteMemoryService` MUST be on `Engine` before `newRunner()` — the Operator factory reads `SqliteMemoryService.Tools()`, nil service → panic
- `stdlog.SetOutput(file)` in `redirectFrameworkLog()` redirects gse dictionary-loading chatter away from TUI
- Default memory limit: 100000 (`service/engine/memory/sqlite.go:WithMemoryLimit`)
- `memory_delete` is NOT in the framework's agentic default tool set — it only works because of the explicit `WithToolEnabled(memory.DeleteToolName, true)` in the factory

## Context Management

HackerTeam uses three complementary mechanisms to prevent context overflow:

### 1. Session Summarization (`service/engine/session/summarizer.go` + `service/engine/members.go`)
- `WithAddSessionSummary(true)` on both agents (Operator + Worker) enables summary injection
- Summarizer triggers at `WithContextThreshold(WithContextThresholdRatio(CheckTokenThresholdPercent))` (`0.70` × resolved `ContextWindow`, with `CheckTokenThresholdPercent = 0.70`) — keeps async/intra-run summarization ahead of the `0.75` pre-LLM sync compaction guard
- `WithSkipRecentContext` preserves the last complete interaction cycle (from last user message to tail) from being summarized — keeps current turn intact in prompt
- `WithToolResultFormatter` truncates tool results to 1000 runes (head 500 + tail 500) before entering summary model input — especially valuable for Worker tool outputs (nmap, sqlmap) that can be 50K+ tokens. Only affects summary input; original events remain intact
- `WithSyncSummaryIntraRun(true)` on both agents — enables synchronous summary refresh between LLM loop iterations. Critical for Workers running long command chains (nmap scans, exploit attempts) where async summary may arrive too late
- `WithSessionSummaryInjectionMode(SessionSummaryInjectionUser)` on Worker only (`summaryToUser: true`) — injects summary into the user message instead of the system message. Worker's system prompt carries the SOP, command rules and output contract; keeping the system area clean prevents the summary from competing with it
- Token counting uses `model/tiktoken` (BPE), configured via `summary.SetTokenCounter(counter)`
- Summary model is the same as main model; for DeepSeek reasoning models, the token counter falls back to `cl100k_base` (within ~4-7% of DeepSeek's actual count per empirical testing)
- **Worker risk**: a Worker's tool results (nmap, sqlmap, gobuster) can be 50K+ tokens each; several parallel Workers multiply that. If the summarizer's first attempt fails, the child session grows unbounded — check `HackerTeam.log` for "summary worker failed". ToolResultFormatter truncating to 1000 runes reduces but does not eliminate this; main-conversation overflow is handled by Compaction
- Post-summary hook strips `<think>...</think>` tags from summary text

### 2. Context Compaction (`service/engine/members.go` — `contextCompactionOptions`)
- `WithEnableContextCompaction(true)` on both agents (Operator + Worker) enables deterministic tool result compression and the pre-LLM synchronous summary fallback (`maybeCompactContextBeforeLLM`) before each LLM call
- `WithContextCompactionTokenCounter(counter)` uses `tiktoken.New(modelConfig.Model)` (matching summarizer counting instead of default `rune/4`)
- Pass 1 / Pass 2 thresholds scale by `modelConfig.ContextWindow` via `compactionTokenThresholds` so standard `<64KB` outputs stay intact in large windows without breaking prefix KV cache:
  - `≥500K` (e.g. `1M`): **Pass 1 = `32,768`**, **Pass 2 = `24,576`**
  - `128K–500K`: **Pass 1 = `24,576`**, **Pass 2 = `16,384`**
  - `≤64K` / fallback: **Pass 1 = `8,192`**, **Pass 2 = `8,192`**
- **Pass 1**: Historical tool results exceeding the Pass 1 budget (beyond current + `KeepRecentRequests` = 1) → replaced with `[elided]` placeholder
- **Pass 2**: Any tool result (including current request) exceeding the Pass 2 budget → head+tail truncation with `[...N chars truncated...]` marker (especially critical for Workers with huge nmap/sqlmap outputs)
- Triggers pre-LLM sync fallback at 75% context window (`WithContextCompactionThresholdRatio(0.75)`)
- If still over threshold after compaction → sync `CreateSessionSummary` runs as fallback → request rebuilt
- `ForceCleanToolNames`/`KeepToolNames` available for per-tool policy (not currently configured)

### 3. On-Demand Session (`service/engine/members.go`)
- `WithEnableOnDemandSession(false)` disables `session_load`/`session_search` injection on both Operator and Worker (ablation testing showed agents prefer `grep`/`read_file` with zero `session_load` calls across multi-turn tasks, while Pass 2 recovery hints could induce duplicate `session_load` amplification loops in single-turn bursts)

### Troubleshooting Context Overflow
- **Symptom**: API error "requested X tokens exceeds maximum Y" (X > Y)
- **Check**: `HackerTeam.log` for "summary worker failed" — if present, summaries are failing
- **Verify**: `contextwindow` in config MUST be ≤ actual model limit
- **Note**: tiktoken `cl100k_base` vs DeepSeek API token count differs ~4-7% (empirically verified) — not accurate enough to explain 2x+ discrepancies
- **Root cause pattern**: first summary attempt fails → delta grows unbounded → cascade failure → permanent retry loop
- **Fix priority**: (1) keep Context Compaction enabled for tool result size control, (2) lower `CheckTokenThresholdPercent` if needed, (3) use non-reasoning model for summarization as last resort

## TUI v3（整体移植自 HyperBot v3.0.0, commit 9f829f1 "优化TUI展示"）

- **新布局（pull 渲染，整体移植自 HyperBot v3）** — `service/tui/tui.go`（主 model）+ `pull.go`（`pullCmd`/`pullOnce`，`pullInterval=30ms`、`composeInterval=100ms` 重组节流）+ `frame.go`（`applyFrame` 帧落地，逐字段比较防无效重排）+ `component.go`（`recalcComponentSize` 高度分配：viewport 高 = min(maxHeight, 内容行数+1)，未满屏时输入框紧跟内容）。整屏 = `viewport`(消息区) + TodoBar(0~N 行动态) + `textarea`(动态 1→5 行) + `bottom`(单行：spinner + gap + notice)。渲染线程模型：pull 链在 cmd 的 goroutine 上拉引擎状态并做重活（全量重组 + glamour），产出 frameMsg 进 Update（Elm 消息通道，不用 program.Send）；按键永不被渲染阻塞。
- **glamour** — TUI 侧 `render.go` 按 `componentWidth` 每次直建 renderer（不缓存）；渲染失败退回原文，不要吞掉整条回复。行尾填充剥离（`glamourTailPad`）后必须给非空行补 `\x1b[m`，否则颜色跨行泄漏。
- **错误自动重试（"配置层健康检查"语义）** — `service/engine/retry_controller.go`：`defaultErrorMaxTimes=3` / `defaultErrorSleepGap=3s`，每轮 `SubmitInput` 里 `newTurnRetry` 重建控制器（计数不跨轮）。归零条件：`agentRunOnce` 收到任何带 Choices 的 Response 事件（第一个 token 即归，含流式部分块）——能吐 token = 链路与鉴权健康，中途断流重试期望为正，自动重试到成功为止；零输出失败（401/连接拒绝/上下文超限 400）3 次耗尽写 `RecError` 交还用户。退避用 `retrySleep` 按 200ms 分片轮询 `consumeCancelRequested`，ESC 可打断。重试传空 prompt（首次 user 消息已在 session，不喂回错误详情）。
- **启动横幅** — `service/tui/banner.go`。挂在 `Init` / `ApplyFirstStartupConfig` 就绪尾段（先 `setStartupInfo` 再 `setBootState(BootReady, nil)`）；Engine 侧 `startupInfoLines()` 决定内容（`flush()` 阶段即调 `refreshMCPFromConfig()` 惰性实例化 `mcpToolsets`，保证首屏 `mcp` 计数真实准确；skills 数 = `Skills/` 下含 `SKILL.md` 的子目录数），TUI 侧无边框双栏拼版（`compose(width)`，窄屏降级 `composeCompact`）；`pullState` 缓存 `bannerLines`，resize 时按新宽度重排。
- **系统消息不带装饰符号** — 语义由颜色承载（红=错误、黄=警告、绿=成功、青=信息）。样式 helpers 在 `service/tui/styles.go`（charmtone 调色板）：`errText`（ERROR 徽章 + 弱化正文）/`warnText`/`summaryText`（状态消息）与 `noticeXxx`（通知栏）不带符号。状态消息与正文同签"**compose 阶段排完版、viewport 零改写**"契约（viewport SoftWrap=false 只横向裁切不换行）：宽度作参数（error/warn/summary 经 render.go 的 boundaryViews 分发表扣 `msgIndentW`，fatal 整行宽），经 `wrapStatusText` 清洗（剥 ANSI、\r 归一、tab 展开——tab 测宽为 0 而终端展开到制表位，含 tab 行会"测量达标、实际超宽"越界）后按 `ansi.Wrap` 词级折行、超长无空格词回退按列硬折；`errText` 徽章只出首行、续行悬挂缩进 8 列；多行文本经 `colorLines` 逐行独立 SGR（成对 reset，防跨行串色）。
- **每类事件只在源头打一次** — 错误在 `agentRunOnce` 的两个 return 分支各打一次（Run/Terminal，进消息日志便于回溯），取消通知由 `turn`/`agentRunOnce` 兜底消费（事件流可能被取消截断）。新增错误/中断类输出前先确认源头有没有打过。
