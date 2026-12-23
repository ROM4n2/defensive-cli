# Pi 后台任务产物与 DFS 输入树隔离（#68 / W2）

状态与适用范围（2026-12-24 实测）：Pi `1.11.0`（Windows x64）、`pi-background-tasks` `2.6.10`（本机安装并经实机运行；另交叉核对 npm 最新 `2.8.0` 源码）、Git `2.56.0.windows.4`。本文的宿主实机正负例只在 Windows 上验证；Linux / macOS 的真实 Pi 宿主行为为 **UNVERIFIED**。本文只负责 `bg_run` 产物与 DFS 输入树的隔离规则；`bg_wait`、`bg_kill` 等宿主等待与取消问题见 [`host-result-recovery.md`](host-result-recovery.md)。

## 结论速览

- **宿主原生外置不可配置（阻塞）**：当前版本 `bg_run` 没有任何官方配置项、环境变量或工具参数能把产物目录移到工作树之外。它的目录是源码里硬编码的 `join(ctx.cwd, '.pi', 'tasks', runId)`。
- **当前可行的回退方案（需用户手动选择）**：在 **DFS 已具备 W1 M4 快照（含合入提交 `1e24eba`）** 的前提下，由你本人往本地 `.git/info/exclude` 加一条精确目录规则 `/.pi/tasks/`（首选），或根 `.gitignore` 加同一规则（团队共享时才考虑）。
- **不要做的事**：不要忽略整个 `.pi/`；不要用 NTFS junction 假装外置；不要提交指向本机绝对路径的符号链接；不要依赖 DFS CLI 或 doctor 替你改 ignore（它们不会这么做）。

## 1. 为什么 `bg_run` 原生外置不可行（源码依据）

`bg_run` 不是 Pi 核心内置工具，而是由扩展包 `pi-background-tasks` 注册（`src/extension.ts:958-959`）。本机扩展目录为 `~/.pi/agent/npm/node_modules/pi-background-tasks/`。以下文件行号均相对该包的 `2.6.10` 版本（`2.8.0` 差异单列）：

| 检查点 | 位置 | 事实 |
|---|---|---|
| 工具参数 schema | `src/extension.ts:127-161`（`2.8.0` 为 `123-157`） | `bg_run` 只接受 `name`、`command`、`isAgent` 及 `description`/`timeoutSeconds`/`notifyOnCompletion`/`triggerOnCompletion`/`surviveReload`，没有 `outputDir`、`cwd` 或任务目录参数 |
| 配置解析器 | `src/core/config.ts:109-115` | `parseBackgroundTasksConfig` 只读 `PI_BG_FEATURES` 和 `PI_BG_DOCK_SHORTCUT` 两个环境变量，不读路径配置，也不读项目 `.pi/settings.json` |
| 其他 `PI_BG_*` 环境变量 | `docs/operations/configuration.md` 及 `src/core/registry.ts` | 只控制输出字节上限（`PI_BG_MAX_OUTPUT_BYTES`）、shell 选择（`PI_BG_SHELL`/`PI_BG_SHELL_PATH` 等）、更新检查与遥测开关。`2.8.0` 新增的 `PI_BG_FOOTER_DISPLAY` 也只是显示开关（`2.8.0` `config.ts:123-129`） |
| 落盘目录拼接 | `src/core/registry.ts:1262-1271`（`2.8.0` 为 `1268-1271`） | `runtimeDirAbs = join(ctx.cwd, '.pi', 'tasks', runId)`，其中 `runId` 为 `<sessionId>-<pid>`（`1264-1267`）。编译入口 `dist/extensions/background-tasks.js` 引用的 `dist/src/core/registry.js:917-918` 与此一致 |
| 任务文件与 cwd | `src/core/registry.ts:1445,1455-1457,1480,1630-1635` | 每个任务写 `<dir>/<taskId>.output` 和 `<dir>/<taskId>.json`，子任务 `cwd` 固定为 `ctx.cwd` |
| 会话启动预建目录 | `src/extension.ts:705-714` | `session_start` 时就调用 `ensureRuntimeDir`，即使还没调 `bg_run`，磁盘上也会先出现空的 `.pi/tasks/<sessionId>-<pid>/`（空目录不进 Git 树，写文件后才开始污染状态与树） |

实际产物路径是 `<cwd>/.pi/tasks/<sessionId>-<pid>/<taskId>.json` 和 `<taskId>.output`（单层 `<sessionId>-<pid>` 目录，不是 `<session>/<task-id>/` 子目录）。

### 1.1 与兄弟工具目录的精确边界

`ensureRuntimeDir` 是多个工具共用的运行目录：普通 `bg_run`/`/bg`（`registry.ts:1630`）、`bg_delegate`（`registry.ts:2079-2084`）和 `bg_run_pi_attested`（`registry.ts:2262`）都会把自己的 `<id>.output`/`<id>.json` 运行时日志放进 `.pi/tasks/<sessionId>-<pid>/`。因此 `/.pi/tasks/` 规则对这些**位于该目录内的运行时日志**都会生效。

但它们各自的额外产物不在这个目录里：

- `bg_delegate` 另写 `<cwd>/.pi/delegate/<runDirName>/<taskId>/`（`src/core/delegate/artifacts.ts:161-163`）。
- `fusion_*` 写 `<cwd>/.pi/fusion/<sessionDirName>/<runId>`（`src/core/fusion/artifacts.ts:568-569`）。
- `bg_run_pi_attested` 还会往用户指定的任务 cwd 相对路径 `reportPath` 写报告（`src/extension.ts:170-173`、`registry.ts:2266`），路径由调用者任意决定。

本文只对普通 `bg_run` 做了真实宿主实机运行验证；兄弟工具加规则后的完整表现是 **UNVERIFIED**。上述额外目录与自定义报告路径**一律不忽略**，它们写入期间触发 DFS 拒签属于正确的失败关闭行为，不是缺陷。

## 2. 安全前提：为什么依赖 W1 快照

`/.pi/tasks/` 规则让 Git 忽略该目录下的**未跟踪**文件。未跟踪任务日志的排除在冻结 Python 与 Go 上一致生效；但“**已跟踪且被忽略**”的路径需要 W1 M4 快照才能保护。

- **W1 M4（已随 PR #77 合入，squash 提交 `1e24eba`）**：Go 的 [`WorktreeTreeHash`](../go/internal/git/git.go#L311) 先用 `git ls-files --stage -z --full-name` 从真实 index 读出跟踪条目，经 `update-index -z --index-info` 灌入全新临时索引，再执行 `git add -A` 和 `git write-tree`。所以即使 `.pi/tasks/` 下某个文件已被跟踪并命中忽略，它的工作树内容仍入树。
- **W1 之前的快照实现（M0）**：旧 Go 和冻结 Python v4.5.0（[`worktree_tree_hash`](../src/dfs_cli/common/gitops.py#L266)，Python 按 ADR-0001 冻结）都在**空临时索引**上执行 `git add -A`，会把“已跟踪但命中忽略”的文件从新树里漏掉。若对这种文件加了排除规则又改了它，M0 树哈希不变，旧回执仍会满足 Stop（见 §4 N4）。
- **自查你的快照构建**：开发期不同提交都可能显示同一个 `dfs-cli --version` 字符串（如 `5.0.0-dev`），不能只看版本号判断。在源码 checkout 里跑：
  ```bash
  go -C go test -count=1 ./internal/git -run TestWorktreeTreeHashCommittedThenExcluded
  ```
  该测试在 W1 之前的代码上会失败（漏算已跟踪忽略文件），在含 W1 M4 的代码上通过。
- **自查是否存在被跟踪的忽略文件**：运行 `git ls-files -ci --exclude-standard`。如果输出里包含 `.pi/tasks/` 下的文件，说明它已被 Git 跟踪且命中忽略——在没有 W1 M4 的快照下，它的修改会被漏算。

## 3. 手动设置与撤销（只由你本人执行）

`dfs-cli`、doctor、Pi 扩展都**不会**替你写 ignore 文件，也不会自动改宿主配置。确认接受 §2 前提后，在目标仓库根目录手动运行以下任一方式。

### 方式 A（推荐）：本地 `.git/info/exclude`

不修改任何 tracked 文件、不占 `git status` 和 diff 预算、不随提交或推送分发给协作者。通过 `git rev-parse --git-path info/exclude` 定位，不硬编码 `.git/...` 相对路径。

Git Bash（统一写 LF）：

```bash
EXCLUDE_FILE=$(git rev-parse --path-format=absolute --git-path info/exclude)
grep -qxF '/.pi/tasks/' "$EXCLUDE_FILE" || printf '/.pi/tasks/\n' >> "$EXCLUDE_FILE"
```

Windows PowerShell（已实测 CRLF 与 LF 在 `.git/info/exclude` 中均可被 Git 2.56 正确识别）：

```powershell
$ex = git rev-parse --path-format=absolute --git-path info/exclude
if (-not (Select-String -Path $ex -Pattern '^/\.pi/tasks/$' -Quiet)) { Add-Content -Path $ex -Value '/.pi/tasks/' -Encoding ascii }
```

注意三点：

- **linked worktree 共享**：`--git-path info/exclude` 解析到公共 Git 目录，规则对该 clone 的所有 linked worktree 同时生效。在其中一个 worktree 加完后，其他 worktree 的未跟踪 `.pi/tasks/` 也会被忽略。
- **撤销**：用编辑器打开该路径文件，手动删掉 `/.pi/tasks/` 那一行即可完全恢复；无其他状态残留。
- **不要写全局 `core.excludesfile`**：全局忽略会影响这台机器上的所有仓库，范围过大，本文不提供也不建议该写法。

### 方式 B（备选）：tracked 根 `.gitignore`

如果你明确希望全团队共享该策略，可在仓库根 `.gitignore` 加一行 `/.pi/tasks/` 并提交。代价是：它是 tracked 变更（占 Stop diff 预算、进入提交历史），且对所有拉取它的 checkout 生效——包括尚未升级到 W1 M4 的旧构建。团队采用前请确认基线已含 W1。

### 规则字面量为什么必须是 `/.pi/tasks/`

- 带前导 `/`：只锚定仓库根目录，不误伤 `packages/foo/.pi/tasks/` 这类嵌套路径。
- 带尾斜杠 `/`：只匹配目录，不匹配恰好名叫 `tasks` 的普通文件。
- 不写 `/.pi/tasks`（无尾斜杠）或 `.pi/tasks/`（无前导斜杠）等其他变体，避免语义边界漂移。

## 4. 正负例（真实 Pi `bg_run` + Go 候选实机结果）

以下结果来自 2026-12-24 的隔离实测：真实 `pi --agent-dir <临时目录> --no-extensions -e <扩展入口>` 加载 `pi-background-tasks@2.6.10`，由本地 OpenAI SSE mock provider 发起一次 `bg_run`（`isAgent:false`、禁用自动唤醒，每秒输出一行 tick、持续 16–18s），并在后台任务持续写日志期间用真实 CLI 执行约 5s 的 pytest。测试项目临时文件不含任何全局忽略扩展名（注意：宿主全局 `~/.gitignore_global:43` 有 `*.log`，命名 `.log` 文件会额外命中全局规则）。

### 正例（前提：W1 M4 构建 + 手动 `/.pi/tasks/`）

**P1 · 后台写入期间 `run` 正常签发、Stop 放行**

前置：临时仓库已跟踪非任务文件 `.pi/keep.txt`（内容未改），无其他未跟踪文件；用户已手动把 `/.pi/tasks/` 加入 `.git/info/exclude`。启动 `bg_run` 后约 2 秒执行 `dfs-cli run`，随后执行 `dfs-cli check --mode stop`。

实测预期：

- 整个运行期间及任务结束后，M4 树哈希恒定（本例四点采样均为 `8f47cd2a855f…`），`git status --porcelain` 输出为空（`""`）；磁盘上 `.pi/tasks/<sessionId>-<pid>/<taskId>.json/.output` 仍在正常生成。
- `dfs-cli run` rc=0，输出含 `verified: all @ tree 8f47cd2a85`（哈希为你当前真实树），回执文件 `<git-dir>/dfs-state.json` 记录同一 `tree_hash`、`fail_count=0`。
- 活跃写入期间和任务完成后的 `dfs-cli check --mode stop` 均 rc=0、无阻断输出（`clean` 分支）。
- 任务本身终态 `status=completed`、`exitCode=0`（示例任务 ID `b8619444e`）。

**P2 · 非任务 `.pi/` 文件被改后 Stop 阻断**

接 P1（已签发 `8f47cd2a85…` 回执），修改 `.pi/keep.txt`。

- `git status --porcelain` 变为 ` M .pi/keep.txt`，树哈希改变。
- `dfs-cli check --mode stop` rc=1：
  ```text
  [BLOCK] worktree does not match the last verified tree (verified=8f47cd2a85, now=cae9571257)
  [NEXT] run bare `dfs-cli run` (with no target path) to record a receipt before ending the turn (attempt 1/3).
  ```
- 证明精确规则没有把整个 `.pi/` 藏起来。

**P3 · `.pi/tasks/` 下已跟踪文件被改后 Stop 阻断（W1 M4）**

前置：`.pi/tasks/seed.log` 先用 `git add -f` 提交跟踪，之后再往 `.git/info/exclude` 加 `/.pi/tasks/`（先 `git ls-files` 确认它确实在 index 里）。在 `bg_run` 运行期间先跑一次 `dfs-cli run` 签发（rc=0），再只修改 `seed.log`。

- 签发树包含 `seed.log`（示例 `e325f80465a108…`），随后仅改 `seed.log` 后 M4 树变为 `04cd81767da5…`（确实改变）。
- `dfs-cli check --mode stop` rc=1：`[BLOCK] worktree does not match the last verified tree ...`。
- 同一状态下旧 M0 树保持不变（示例前后均为 `33a7bb3ada80…`）——这正是 N4 的危险来源。

### 负例与反模式（不要照做）

**N1 · 默认配置不加任何隔离（默认必拒签，属正确拦截）**

- `git status --porcelain` 为 `?? .pi/`，M4 树随 `.output` 增长持续变化（实测 `2670df32…` → `db54b5…` → `1ed1e0…` → `42ac14…`）。
- 测试虽然 `1 passed in 5.02s`，`dfs-cli run` 仍 rc=1：
  ```text
  [BLOCK] run: worktree changed while tests were running; no new receipt was issued.
  [NEXT] stop concurrent edits or tracked output writes, then re-run `dfs-cli run`.
  ```
- `check --mode stop` rc=1（无有效回执时提示 `verified=none, now=…`）。DFS 的私有路径过滤只认 `.dfs/` 和 `.worktrees/`（[`gate.go`](../go/internal/gate/gate.go#L13)），`.pi/` 不在其中。

**N2 · 用 NTFS junction 把 `.pi/tasks` 链到外部目录（无效假外置）**

执行 `cmd /c mklink /J <repo>/.pi/tasks <外部空目录>` 后跑 `bg_run`：文件确实写进了外部目录，但 Git `2.56.0.windows.4` 会**穿透目录联接把目标文件当普通文件暂存**——临时索引 `git ls-files --stage` 显示 `100644` 模式的 `.pi/tasks/...json/.output`，而非 `120000` 链接 blob。`core.symlinks=false`（本机默认）和 `core.symlinks=true` 结果相同：M4 树仍变化，`run` 仍 `worktree changed` 拒签，Stop 仍阻断。把本机绝对路径的符号链接提交进 Git 也不可取（污染公共历史、Windows 权限限制，未验证跨平台行为）。

**N3 · 忽略整个 `.pi/`（危险，会静默藏掉真实输入）**

若往 exclude 写 `.pi/`（而非 `/.pi/tasks/`），签发回执后再新建未跟踪的 `.pi/config.local.json`：

- M4 树哈希保持 `82815ffe…` 不变，`git status` 为空。
- `dfs-cli check --mode stop` **rc=0 直接放行**（无变更条目走 `gate.go` 的 `clean` 分支，连回执都不比对）。

同理，`.pi/settings.json` 等非任务 `.pi/` 文件也会被一并隐藏。这就是禁止整目录忽略 `.pi/` 的直接原因。

**N4 · 在无 W1 的旧快照上依赖 `/.pi/tasks/`（已跟踪忽略文件被改仍放行）**

在 `.pi/tasks/seed.log` 已跟踪且命中 `/.pi/tasks/` 的仓库上，用 W1 前的 `1818e09` Go 二进制执行：先 `dfs-cli run`（签出 M0 树 `33a7bb3ada…`，已漏掉 `seed.log`），再只修改 `seed.log`，然后 `check --mode stop`：**rc=0 放行**（M0 树未变，与回执相等；即使 `git status` 显示 ` M .pi/tasks/seed.log` 也照样放行）。紧接着用 W1 二进制跑同一状态的 `check --mode stop`，则 **rc=1 阻断**（新树 `0971d4b1…`）。冻结 Python v4.5.0 同样属于 M0，不受 W1 保护。

**N5 · 其他忽略变体与越界用法**

- 不带根锚定的 `.pi/tasks/`：会忽略嵌套子目录里的同名目录，超出 `bg_run` 根落盘范围。
- 顺手忽略 `.pi/delegate/`、`.pi/fusion/` 或把报告目录也排除：这些目录包含未审的子代理/多模型证据产物；它们写入期间 `run` 拒签是预期的保护行为。

## 5. 残余边界与排障提醒

- **产物物理上仍在工作树内**：`/.pi/tasks/` 只让 Git 不跟踪、不统计未跟踪部分，并不把文件搬到磁盘外部（原生外置阻塞仍在），也不会删除已有日志或清理磁盘空间。已经存在的未跟踪任务文件在加规则后立即不再影响 `git status` 和树，无需删除。
- **不要用 `git add -f` 强制添加任务日志**：一旦把 `.pi/tasks/` 下日志强制暂存为 tracked，它们就会永久作为已跟踪输入进入每次树快照（在 W1 上连后续内容增长都会重新触发树变化），抵消排除效果。若已经误加，需由你本人知情决定是否清理 index，文档不代执行改 index 的操作。
- **外部打包/同步工具不一定遵守 gitignore**：非 Git 工具若打包整个目录，仍可能包含 `.pi/tasks/`。本文的隔离结论只针对 Git/DFS 树与 `git status`。
- **与 DFS 回收边界的关系**：`bg_run` 的会话句柄、`bg_wait` 不适用、`bg_kill` 状态码与 stderr 编码等问题均与输入树隔离正交，见 [`host-result-recovery.md`](host-result-recovery.md)，不要在隔离文档里混为一谈。
