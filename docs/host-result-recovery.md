# 宿主等待与结果回收（#41）

状态：Windows Codex 宿主已完成一次真实长任务验证；当前 Copilot SDK PowerShell 工具完成窄范围句柄验证；Pi 宿主（`bg_run`）已完成单次启动、运行中读取、精确非零终态、取消回收与截断取回实测，但 `bg_wait` 不适用于 `bg_run` 任务 ID。第二宿主（建议 Antigravity）、断线恢复与跨会话进程存活核验仍未验证。本说明不增加 CLI 接口，也不把宿主会话句柄解释为可恢复进程。

## 已验证的单次启动流程

### Codex：真实长任务记录

2026-12-23 的 Windows 测量运行了 `uv run --no-sync --project <原工作区> python -m pytest -q --durations=0 --durations-min=0`：359 passed、0 skipped，外层墙钟 722.70 秒。它不含 `tests/e2e_cli.py`、`tests/e2e_pi.py` 或完整 Go 套件，不是裸 `dfs-cli run`，也没有签 Stop 回执。宿主记录为一次 `exec_command` 启动，约 10 秒后取得原会话；后续只对该 `session_id` 发送空输入并长等三次（300.02、300.01、117.01 秒），最后取回退出码 0 和摘要。启动 1 次、模型 sleep 0 次、重复运行 0 次、人工介入 0 次。发生过一次输出截断，使用原日志引用取回明细；这不是通知推送。命令计时与会话计时起点不同。

执行规程：

1. 启动前记录任务、工作树、有效范围、命令和输入树；只启动一次。保存宿主返回的原始会话 ID。
2. 任务仍活跃时，只对原会话 ID 作无输入等待；本次 Codex 实测单次长等不超过 300000 ms。每次等待受调用方总预算约束。等待窗口结束仅表示这次等待返回，不表示子进程超时；没有新增输出也不表示挂死。
3. 不对同一会话并发读取，不发送无意义输入，不因无通知或暂时无输出而另起任务。
4. 终态时收集真实退出码、stdout/stderr、命令、范围和输入树。若摘要被截断，按宿主返回的原日志引用读取，不重跑来补日志。
5. 把旧结果与当前工作树分开判断：树或有效输入已变时，旧运行结果可留作诊断，但不能作为新树的通过凭据。
6. 会话句柄丢失且运行状态未知时，不盲目再启动。先核对宿主任务是否仍存活及原始终态/输出；只有确认运行已中断且存在适用的续跑记录，才走相应续跑流程。若无法证实，报告“未知”，不报告成功或可恢复。

### 当前 Copilot SDK 工具：句柄烟测

本会话对 PowerShell 工具进行了一次有界烟测：异步调用返回 `shellId=10`，同一 ID 的 `read_powershell` 取回 `[START] host-wait-smoke`、`[END] original-exit=7`，工具终态退出码为 7。此结果证明当前工具 API 可按同一句柄等待并取得非零终态及输出；它不是 Codex `exec_command`/`write_stdin` 的复验，也不证明 dfs-cli 跨会话恢复。

### Pi 宿主（`bg_run` / `bg_status` / `bg_logs` / `bg_kill`）：真实长任务与取消实测

本次 Windows Pi 会话在本仓库根目录用 `bg_run` 做了四次有界实测，唯一 run ID 即任务 ID：`b9d8e4e56`（T1 非零终态）、`b1bd34d90`（T3 取消）、`b9cff9e00`（T4 截断）、`be08f4e1a`（裸 `dfs-cli run` 长跑）。模型 sleep 0 次、重复启动 0 次、人工介入 0 次。

1. **单次启动并取得原句柄（PASS）**：一次 `bg_run` 即返回任务 ID、PID 与输出文件路径；`triggerOnCompletion:false` 时终态通知仍送达，但不触发新回合。
2. **运行中按原句柄读取（PASS，流式）**：任务运行约 10 秒时 `bg_logs` 取回 `[START] t1-pi-host-h41` 与 `[TICK] t1-1..t1-3` 部分输出，并指向完整输出文件 —— 输出是流式可读的，不是只在终态给出。
3. **精确非零终态（PASS）**：T1 以 `exit 7` 结束，终态通知给出 `status=failed`、`exit-code=7` 与输出文件；`bg_status` 同样报告 `exit=7`。退出码未被包装成 0/1。
4. **取消与回收（PASS，独立核验）**：对约 48 秒的 T3 调 `bg_kill` 后，用外部 PowerShell 按命令行 token 与 `ParentProcessId` 查询，`cmd.exe` 与其 `PING.EXE` 子进程均无匹配、无孤儿；输出文件停在 797 字节且 mtime 停在 kill 时刻，之后不再增长。
5. **截断按原引用取回（PASS）**：T4 输出 219054 字节 / 3002 行，首行 `[START]`、末行 `[END]` 完整落盘；`bg_logs` 内联只保留**尾部**（`maxBytes=5000` → 显示 4.9KB、省略 209.0KB）并给出完整文件路径。首个失败若位于头部，内联视图不可见，必须按引用读文件。

同时记录四个真实缺陷或边界：

- **`bg_wait` 不适用于 `bg_run` 任务**：对 `b1bd34d90` 用精确 ID 与前缀 `b1bd` 调用 `bg_wait` 均返回 `No active run matched`，而同一时刻 `bg_status` 显示该任务 `running 17s`、输出文件从 45 字节增长到 66 字节。因此 Pi 宿主的“同句柄有界等待”只能用 `bg_status`/`bg_logs` 做有界轮询加终态通知，不能用 `bg_wait`。假设（未证）：`bg_wait` 面向 async subagent/provider run，而非 `bg_run` 任务。
- **取消诊断分类错误**：`bg_kill` 报告 `Killed`，但其 `taskkill` 未带 `/F`，stderr 明确报告无法终止 `conhost.exe`、一个子进程与 `cmd.exe` 自身（“只能强制终止控制台窗口进程”“一个进程的子进程仍然运行”），宿主却记为 `treating as an already-exited race`。进程最终确实消失（上面第 4 条独立核验），但“已退出竞态”的归因与事实不符。
- **kill 与失败同码**：被取消的任务终态通知为 `status=killed`、`exit-code=1`，与真实失败退出 1 无法从退出码区分，必须读 `status` 字段。
- **stderr 编码**：`taskkill` 的 GBK stderr 被按 UTF-8 解码，宿主诊断里出现替换字符乱码。

## 宿主能力表

| 能力 | Windows Codex（真实长任务） | 当前 SDK PowerShell 工具（烟测） | Pi 宿主（`bg_run` 实测） | Antigravity |
|---|---|---|---|---|
| 单次启动并取得原句柄 | **PASS**：1 次启动，约 10 秒后取得 session ID | **PASS**：异步调用返回 shell ID | **PASS**：1 次启动即返回 task ID/PID/输出路径 | **UNVERIFIED** |
| 同句柄无输入有界等待 | **PASS**：3 次，单次最长 300.02 秒 | **PASS**：同一 shell ID 读取 | **不可用**：`bg_wait` 对 `bg_run` 任务 ID（精确与前缀）均返回 `No active run matched`，只能 `bg_status`/`bg_logs` 有界轮询 | **UNVERIFIED** |
| 取得真实退出码与最终输出 | **PASS**：退出 0、摘要取回 | **PASS**：退出 7 和首尾标记取回 | **PASS**：退出 7 精确，3002 行完整落盘 | **UNVERIFIED** |
| 完成通知推送 | **未观察到**：使用阻塞等待，不是通知 | **未测** | **PASS（送达）**：终态通知携带 task-id/status/exit-code/output-file；通知不是验收 | **UNVERIFIED** |
| 流式/缓冲收取方式 | **UNVERIFIED**：原记录未注明 | **UNVERIFIED**：未测 | **PASS（流式可读）**：运行中 `bg_logs` 取回 `[START]` 与 tick1–3 | **UNVERIFIED** |
| 截断日志按原引用取回 | **PASS**：本次一次取回明细 | **未测** | **PASS**：219054 字节完整落盘；内联只保留尾部并给出完整路径 | **UNVERIFIED** |
| 取消/强杀回收 | **未测** | **未测** | **PASS（独立核验）**：`bg_kill` 后无匹配进程、无孤儿、输出冻结 | **UNVERIFIED** |
| 句柄丢失/宿主重启后恢复 | **UNVERIFIED** | **UNVERIFIED** | **UNVERIFIED** | **UNVERIFIED** |
| 独立确认子进程存活、PID 与任务/工作树绑定 | **UNVERIFIED** | **UNVERIFIED** | **部分 PASS**：取消路径用外部 PowerShell 按 token/ParentProcessId 独立核验；存活路径未做跨会话核验 | **UNVERIFIED** |

状态只覆盖记录中的具体宿主和调用路径；不得从一个成功终态外推断线、强杀、重启或第二宿主能力。

## 宿主任务产物与 DFS 输入树（实测边界）

`bg_run` 把每个任务的元数据与输出写在仓库内的 `.pi/tasks/<sessionId>-<pid>/<taskId>.json` 与 `<taskId>.output`（单层 `<sessionId>-<pid>` 目录，2026-12-24 源码与真实宿主复核确认）。该目录**未被忽略**时：`git status --short` 显示 `?? .pi/`，`git add -A` 会把 `.pi/tasks/...` 的条目暂存进树。而当时 Python 实现的 `worktree_tree_hash` 是 `git add -A` + `git write-tree`（`src/dfs_cli/common/gitops.py:266`），所以：

- 在本次未隔离且输出持续变化的工作区中，宿主任务改变 DFS 输入树。实测 tree hash 依次为 `1b6c4221…`（交接时）→ `b8edfbf0…` → `41e7a6c8…` → `b6354a10…` → `d51135e9…`，全部由 `.pi/tasks/` 增量造成。
- `dfs-cli run` 在**启动时**快照 `initial_tree`（`src/dfs_cli/runner.py:975`），并在**运行结束后**重新计算树做比对。实测（任务 `be08f4e1a`，裸 `dfs-cli run`，无 `.dfs.toml` 时按上一条回执的 target 执行）：

  ```
  [RUN] .../pytest.exe -q tests/test_go_interop.py still running (elapsed 180.1s, ...)
  [BLOCK] run: worktree changed while tests were running; no new receipt was issued.
  [NEXT] stop concurrent edits or tracked output writes, then re-run `dfs-cli run tests/test_go_interop.py`.
  54 passed in 187.01s (0:03:07)
  ```

  测试全绿（54 passed），但**回执未签发**：唯一的树变更来源就是 `bg_run` 自己在运行期间持续写的 `.output`。在该未隔离配置下，若后台输出在两次树快照间发生变化，DFS 必须拒绝签发回执；这不是测试失败，也不能外推到所有 Pi 配置。
- 结论：宿主任务产物必须与 DFS 输入树隔离。`.dfs/` 与 `.worktrees/` 已经通过 `.git/info/exclude` 排除（第 9、10 行）。本会话当时曾在本地 `.git/info/exclude` 临时补上整个 `.pi/` 做观测（未跟踪，不进 PR），补上后 `git status --short` 不再出现 `?? .pi/`，树 hash 从 `a2b04089…` 变为 `d53cdb01…`。**后续复核证明整目录忽略 `.pi/` 过宽**：它会同时隐藏非任务 `.pi/` 文件（例如新增 `.pi/config.local.json` 后树不变、Stop 走 clean 分支直接放行），因此该临时做法不作为推荐方案。当前操作员隔离方案、W1 快照前提与正负例统一由 [Pi 后台任务产物与 DFS 输入树隔离](host-task-isolation.md) 给出；背景跟踪 [#68](https://github.com/ROM4n2/defensive-cli/issues/68)。

另记一个环境异常：`git check-ignore`（git 2.56.0.windows.4）在本次检查的带尾斜杠路径中均返回 rc=0 并归因到全局忽略文件第 41 行，而该行实际为空、文件中也不存在 `pi` 字样（`grep` 实测）；不带尾斜杠的同一路径返回 rc=1。2026-12-24 复核补充查明：本机全局 `core.excludesfile`（`~/.gitignore_global`）第 43 行确有 `*.log`（第 41 行确为空行），因此文件名命中全局扩展名规则与是否写有 `.pi` 无关；`check-ignore` 报告的归因行号与 `.pi` 检索结果不能用来推断树包含，仍须以隔离临时索引或 `git ls-files` 实测核对，且不能改动用户真实索引。

### Go 候选边界（更新至 W1 快照修复）

W1 M4 快照修复已随 PR #77 以提交 `1e24eba` 合入（含 `docs/adr/0001-go-migration.md` Amendment）：[`WorktreeTreeHash`](../go/internal/git/git.go#L311) 现从真实 index 读取跟踪条目经 `--index-info` 初始化临时索引再 `git add -A` / `git write-tree`，[`run.go`](../go/internal/run/run.go#L237) 仍在执行前取 `initialTree`、执行后再次取树并拒绝变化的树。2026-12-24 已在 Windows 真实 Pi `bg_run` 宿主下用含 W1 的 Go 二进制实机复验（不再仅是源码核对）：默认未忽略 `.pi/tasks/` 时测试全绿仍拒签、Stop 阻断；由用户手动精确加 `/.pi/tasks/` 后，运行期正常签发且 Stop 放行、非任务 `.pi/` 或已跟踪文件修改仍阻断。具体步骤、`/.pi/tasks/` 必须搭配 W1 M4 的原因及冻结 Python v4.5.0 的已知差异，统一见 [Pi 后台任务产物与 DFS 输入树隔离](host-task-isolation.md)。

## DFS 进程回收边界

宿主等待与 DFS 子进程回收是两个不同层次。`process.Run` 在同一次调用中排空双流并等待进程及读者结束；超时/取消路径调用进程树终止与限时清理，结果中区分 outcome 和 cleanup error（见 [`process.go`](../go/internal/process/process.go)）。真实进程测试覆盖超时后代持有管道、父进程先退出但后代仍运行、取消只启动一次及进程回收（见 [`process_test.go`](../go/internal/process/process_test.go)、[`test_go_process.py`](../tests/test_go_process.py)）。这些测试证明本机执行器的回收边界，不证明宿主断线后可重新接入原进程。

## 未决验证

- 在 Antigravity 用同一套单次启动/同句柄等待/终态取回步骤复验，分别记录触发、实际执行、结果收集三个时点，并区分流式与缓冲输出。未取得真实结果前，不填能力推断。
- 断线、强杀、句柄过期和进程身份错配必须单独注入；PID、旧回执或单独一个句柄都不足以证明结果适用于当前输入树。
- 续跑是否可用由独立的有效进度和输入匹配规则决定；本报告不为无效/缺失记录承诺恢复，也不自动重试。
- Pi 宿主：`bg_wait` 与 `bg_run` 任务 ID 的关系需由宿主侧确认（本报告只记录实测不匹配）；取消路径的 `taskkill` 未带 `/F` 与“已退出竞态”归因需宿主修复后复验。
- Pi 宿主：本次 `.pi/tasks/` 持续写入使回执失效；隔离产物、真实 Go 回归及已跟踪路径负例单独由 #68 验收。
- 跨会话/断线后原进程存活、宿主重启后按原句柄重新接入，仍未验证。
