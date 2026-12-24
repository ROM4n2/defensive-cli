<div align="center">

# defensive-cli (`dfs-cli`)

**面向 AI 编码代理的轻量渐进式门禁 —— 一扇几乎不消耗模型注意力的隐形安检门**

[![Version](https://img.shields.io/badge/version-v5.0.0-blue?style=flat-square)](https://github.com/ROM4n2/defensive-cli/releases/tag/v5.0.0)
[![Go](https://img.shields.io/badge/go-1.26%2B%20%7C%20Single%20Binary-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-green?style=flat-square)](https://opensource.org/licenses/MIT)
[![Companion](https://img.shields.io/badge/companion-defensive--skills-6e40c9?style=flat-square)](https://github.com/ROM4n2/defensive-skills)

**简体中文** | [English](README.en.md)

</div>

> [!NOTE]
> v4.2.0 是一次结构性轻量化重构：删除了 `ledger` 四步状态机、`ship`、`bench`、独立 `scan` 命令与脚本拷贝（vendoring）层。
> 工具收敛为**四条命令**与**三层渐进式防线**，退出码统一为 `0`（放行）/ `1`（阻断）。
> 该版本按维护者要求以 minor 号发布，但**不向后兼容**：升级前请阅读 [CHANGELOG 的 Breaking changes](CHANGELOG.md)。

---

## 设计信条

| 信条 | 落地方式 |
|---|---|
| **模型只需记住一件事** | 高频命令只有 `dfs-cli run`；其余由 Git 钩子与 Stop 钩子自动触发 |
| **二元退出码** | 全线 `0` 放行 / `1` 阻断，没有需要背诵的退出码表 |
| **阻断必带现场指令** | 每次阻断输出 `[BLOCK]`（失败原因）+ `[NEXT]`（下一步该执行什么）；达到重试上限时下达停机指令 |
| **零配置可用** | 无 `.dfs.toml` 时按仓库特征探测引擎（`pytest -q` / `go test ./...` / `npm test`） |
| **单二进制零运行时依赖** | Go 编译的原生单文件（Windows x64 / Linux x64），无需安装 Python |
| **运行态不污染工作区** | 回执写入 `<git-dir>/dfs-state.json`，天然支持多 `git worktree` 并行 |
| **只读树哈希** | 临时 `GIT_INDEX_FILE` + `git add -A` + `git write-tree`，绝不触碰用户暂存区 |

---

## 三层渐进式防线

| 层 | 触发者 | 耗时 | 检查内容 |
|---|---|---|---|
| `check --mode stop` | Agent 的 `Stop` 钩子（默认） | 毫秒~秒 | 无改动直接放行；受保护路径、Diff 预算、新增跳测标记、树哈希回执核验；3 次连续阻断后停机 |
| `check --mode pre-commit` | Git `pre-commit` 钩子 | 秒级 | 暂存区防泄漏、`.dfs/` 隔离、暂存区卫生（大小/行数/冲突/本机路径/AST/EOL） |
| `check --mode ci` | 远端 CI | 全量 | 全量卫生、全图 Python AST 结构、仓库地图新鲜度、全量防泄漏 |

---

## 快速上手

```bash
# 方式 1：从 GitHub Release 下载预编译二进制并校验 SHA256SUMS，放入 PATH（命令名仍为 dfs-cli）
#   - Linux x64:   dfs-cli-linux-amd64   -> ~/.local/bin/dfs-cli (chmod +x)
#   - Windows x64: dfs-cli-windows-amd64.exe -> PATH 目录并重命名为 dfs-cli.exe
#
# 方式 2：从源码构建（Go 1.26+）
go install github.com/ROM4n2/defensive-cli/cmd/dfs-cli@v5.0.0

# 挂载 overlay pre-commit 钩子，并打印 Agent Stop 钩子配置
dfs-cli install
# 直接把 Stop 钩子写进 .claude/settings.json
dfs-cli install --agent claude

# 按仓库默认策略跑测试并记录 Stop 所需的树哈希回执
dfs-cli run
# 定向测试只用于快速反馈，不创建或覆盖上述回执
dfs-cli run tests/test_api.py

# 收尾/提交前自检（钩子通常已自动调用）
dfs-cli check --mode stop
dfs-cli check --mode pre-commit
dfs-cli check --mode ci
```

**从 Python v4.5.0 升级 / 回退**：卸载或停用旧 Python `dfs-cli` 并把 v5.0.0 二进制放入 `PATH`；常规 `.dfs.toml`、钩子与 `schema_version = "1"` 回执直接互通。如需回退 `v4.5.0`，冻结 Release 仍常驻可下载；若仓库启用了 `[tests.scopes]`，回退前须先从 `.dfs.toml` 移除该表并提交（`v4.5.0` 会拒绝未知键）。

`install` **不会**向目标仓库复制任何脚本：钩子直接调用 `PATH` 中的 `dfs-cli`。升级 CLI 后，在曾接入旧 Stop 钩子的仓库重跑 `dfs-cli install --agent claude`，即可迁移原有命令；其他钩子和全局设置不变。

**Pi Coding Agent（已验证 1.10.0）**：在仓库执行 `dfs-cli install --agent pi`，在已信任的 Pi 项目重启或 `/reload`。安装只写项目的 `.pi/extensions/dfs-cli.ts` 和本仓库 Git 配置；不改 `~/.pi`，不覆盖同名自定义扩展。扩展文件默认通过 Git 的本地 exclude 忽略。Pi 的 PATH 必须能运行 `dfs-cli`（Windows 使用 `uv tool install` 生成的 `dfs-cli.exe`，不经过 shell 执行 `.cmd`）。

该扩展在 Pi 的 `agent_before_settle` 检查同一套 Stop 规则，同一次 Pi 运行最多请求三次额外续跑（首次请求不计入）。仓库的 `[gate].max_stop_failures` 是另一道上限：默认值为 3，若从零连续阻断计数开始且始终不通过，通常第二次续跑后就会终止；已有阻断计数或不可重试判定可能更早终止。仍不通过就显示阻断原因。它不会撤回 Pi 已流式显示的回复或改变 Pi 的退出码。非交互模式在 **stderr** 输出 `[DFS-PI] {"status":"pass|blocked|unavailable",…}`；禁用扩展或未信任项目时没有该行，命令或协议错误返回 `unavailable`，两者都不算通过。这个结果仅表示 Stop 检查，不是仓库验收，不能用 Pi 的退出码代替。


---

## 命令矩阵（全部命令）

| 命令 | 关键参数 | 职责 |
|---|---|---|
| `dfs-cli run [target]` | `target` 仅接受仓库内已存在的测试文件/目录/包路径 | 以锁定模板（参数数组、`shell=False`）执行测试；0 用例的“假绿”判定为失败；默认运行（或 Go 的 `./...`）通过后写入 `<git-dir>/dfs-state.json`，其他定向测试不写回执 |
| `dfs-cli inspect` | `--toml\|--impact` | 静态识别根级测试入口与候选工具，只输出审阅建议，不运行测试或修改配置 |
| `dfs-cli check` | `--mode stop\|pre-commit\|ci\|pre-push`、`--only hygiene\|structure\|map-status\|leak`、`--emit-baseline`、`--ratchet-guard`、`--budget-s`、`--range` | 统一渐进式门禁；`pre-push` 为可选的推送前防泄漏层 |
| `dfs-cli handoff rotate` | `--target`、`--json` | 原子轮转 `.dfs/handoff.md` → `.dfs/handoff.prev.md`，写入仅含 `head_sha`、`branch` 的新 frontmatter |
| `dfs-cli handoff verify` | `--target` | 校验存在性、未被跟踪、已被忽略，且 frontmatter 与当前 `HEAD`/分支一致（支持短 SHA 前缀） |
| `dfs-cli receipt` | `--format text\|markdown`、`--markdown` | 只读回执出口：终端摘要或可粘贴到 PR 的 Markdown，区分全量 / 按需 / 独立验收与当前 / 过期 / 无证据；缓存元数据匹配时也不推断执行或复用来源；不跑测试、不签发回执、Markdown 省略命令参数，分享前检查标签；不代替 CI 或 Flow 独立验收 |
| `dfs-cli install` | `--target`、`--agent none\|claude\|pi`、`--dry-run`、`--print` | 以 overlay 模式串联已有钩子并挂载 `check --mode pre-commit`；输出/安装 Agent `Stop` 钩子 |

---

`dfs-cli run` 和 `dfs-cli run --acceptance` 都是非交互命令：子进程从标准输入立即读到 EOF，不会收到调用方的管道输入。测试或验收需要数据时，请通过文件或参数传入；验收缺少必需输入时，入口脚本应返回非零，而不是把空跑当作通过。

长耗时运行期间，`dfs-cli run` 每 10 秒向 stderr 输出一行心跳，并附带最近一次引擎输出和静默时长（`[RUN] <command> still running (elapsed Ns, last output Ms ago: "<latest output>")`；尚无输出时为 `no output yet`），没有换行符的部分输出也会被即时跟踪，因此测试卡死时能看出最后停在哪一步以及已经静默多久。短于 10 秒的运行输出不变。心跳只能提供进度并被调用方杀掉前的现场，不能延长调用方的硬超时——如果全量套件可能超过 Agent shell 工具的默认超时（例如 120 秒），请在调用时显式调大 timeout，或在迭代阶段使用定向 target / `fast_command`。

### 新仓库：先检查测试入口

运行 `dfs-cli inspect`，查看 Go、pytest、Node 的根级和嵌套候选、可借用的原生能力及 PATH 上的工具是否存在。对唯一明确的根级入口，可运行 `dfs-cli inspect --toml`，仅向 stdout 输出当前配置格式的 `[tests].command` 建议。先人工审阅并新建配置，不要直接重定向到已有 `.dfs.toml`（shell 会在命令执行前截断文件）。

这是只读静态检查，不执行 runner、配置脚本、包管理器或测试，不安装依赖、不写回执，也不自动启用 scopes/cache。Go 使用 go.mod 标记；Python 识别 pytest 标记或明确的 pytest 依赖；Node 只建议已知的 Jest/Vitest/node --test 脚本及 npm/pnpm/yarn 入口。现有配置、混合/嵌套项目、自定义脚本、矛盾的锁文件、未知入口或非空 PYTEST_ADDOPTS 等需人工审阅；这时 `--toml` 阻断而非猜测。工具存在不等于可运行，也不代表已验证过全量测试。原有 `run --discover` 行为不变。

Go 项目还可显式执行 `dfs-cli inspect --impact`，基于上次完整回执树与当前原生导入图输出影子候选；不会执行测试或据此减少全量验证。详见 [影子计划边界](docs/impact-shadow.md)。

### 可选：可信按需选测

`[tests.scopes]` 将显式路径规则映射到测试命令；默认不开启。基于当前 worktree 与上一张完整或按需验证回执的树差异选测，不基于 HEAD 猜测。首次运行、共享或未匹配路径、无法确认基准、`--fresh` 和 CI 都不使用按需选测；`fast_command` 与按需选测不要混用。按需通过仍绑定当前完整树，但回执明确标注 `scoped:<name>`，不会冒充 `all`。

本仓库的 [`.dfs.toml`](.dfs.toml) 已启用保守规则：明确列出的纯文档不跑测试；仅修改一个包的 `*_test.go` 时跑该包全部测试；生产代码、共享输入和未知路径仍走全量。迭代阶段可定向跑包，交接时裸跑一次获得当前树的实际范围回执。远端 CI 继续独立执行 `go test -count=1 ./...`。任意仓库需要根据实际依赖维护规则，不能直接照搬本仓库配置。

### 可选：长套件分片续跑与软超时

在 `.dfs.toml` 的 `[tests]` 设置 `resume = true` 后，裸 `dfs-cli run` 会把 pytest 套件按测试文件（来自 collection 或按 diff 推导的变更测试文件）、Go 套件按实际含测试文件的 package 拆成分片逐个执行。每个分片通过后立即把已完成分片写入 `<git-dir>/dfs-run-progress.json`，进度绑定当前工作树哈希和有效测试命令；被调用方硬超时杀掉后，下一次同 tree、同命令的裸 `dfs-cli run` 会跳过已完成分片继续跑剩余分片，全部通过后才写入 Stop 回执并清除进度。工作树或测试命令一旦变化，旧进度自动失效。`resume` 默认关闭；`fast_command`、带 target 的运行以及 `--acceptance` 不使用分片续跑。

可同时设置 `run_timeout_s`（整次 `run` 的软超时预算，单位秒，包含分片发现/收集；缺省或 `0` 表示关闭）。到点后 `dfs-cli` 会终止当前子进程、保留已完成分片进度，并在 stderr 输出已完成/待跑分片清单和 `[BLOCK]`/`[NEXT]` 两行提示；下一次裸 `dfs-cli run` 继续剩余分片。调用方硬超时仍可能先杀掉进程，此时依赖每个分片完成时已增量落盘的进度续跑，因此软超时应设在调用方硬超时之下。

分片续跑和本地回执一样只绑定工作树与命令，不证明环境未变、测试间没有跨文件状态依赖，也不保证整套测试在同一次进程中通过；单个分片超过超时预算时仍会卡住，需要拆分大测试文件或调大 `run_timeout_s`。CI 仍应独立整跑。

### 本地复用上次全量通过（仅 Go，默认关闭）

在 `.dfs.toml` 的 `[tests]` 下设置 `reuse_full = true`。它只接入裸跑的 `go test ./...` / `go test -count=1 ./...`，并要求仓库自己确认测试可复用。命中显示 `reused … (not rerun)`，保留原验证时间；用 `dfs-cli run --fresh` 重新验证。未命中时重新执行完整套件，不借 Go 自身的测试结果缓存来填这条记录。

仅保存最近一次真正通过的记录，位置是每个 worktree 的 `<git-dir>/dfs-run-last-pass.json`。工作树内容、实际命令、Go 工具链、进程环境变化或记录损坏时不复用。分片续跑、定向、快测、验收和常见 CI 环境不使用这个缓存。外部 workspace、GOFLAGS 或仓外本地替换等无法确认时退回正常流程。依赖时间、外部服务、忽略文件、仓外可变输入或 Go 模块缓存被就地修改的套件不要开启；CI 应继续独立跑。


### 可选：仓库验收回执

在 `.dfs.toml` 的 `[tests]` 添加 `acceptance_command = ["python", "scripts/run_acceptance.py"]`，
替换成仓库自己的完整验收入口。该选项运行的是仓库验收命令，而不是普通测试命令。

- `dfs-cli run --acceptance` 只运行配置的验收命令，不接受路径参数；成功才记录验收回执。
- `dfs-cli check --require-acceptance` 单独检查本地验收回执，不执行测试，也不改 Stop 的重试计数。
  即使工作树干净，也需要匹配的验收回执。普通回执和升级前的旧回执都不算验收。

验收回执只对应当前工作树和验收命令，不证明环境未变、测试被隔离或待合并提交已通过。
共享仓库合并前，CI 应独立重跑验收，而不是复用 Agent 的本地回执。

没有根级清单或显式命令时，裸 `dfs-cli run` 也能运行明确的扁平 pytest 项目，例如根目录只有 `calc.py` 和 `test_calc.py`。识别只检查有限数量的根目录条目，不递归扫描；Git 忽略的 Python 文件、未知目录、其他工程文件或非空的 `PYTEST_ADDOPTS` 都不会被自动认作全量入口。此路径运行完整 pytest 套件，不使用变更文件捷径。范围不明确时请设置 `[tests].command`。如有子项目，可用 `dfs-cli run --discover` 查看候选（只读，不跑测试、不写回执）；`dfs-cli run server/...` 只验证指定 Go 子模块，不生成全仓回执。

## 配置：可选 `.dfs.toml`

无配置文件时全部使用仓库特征探测出的安全默认值。

```toml
# 锁定测试引擎（数组形式，始终 shell=False 执行）
[tests]
command = ["pytest", "-q"]
fast_command = ["pytest", "-q", "-x"]     # 可选：run 无 target 时的快速分层
                                            # 未配置时按 git diff 推导变更的测试文件
resume = true                               # 可选：裸 run 按 pytest 文件 / Go package 分片续跑（默认 false）
run_timeout_s = 90                          # 可选：整次 run 的软超时秒数（缺省或 0 关闭）

[gate]
protected_paths = [".github/workflows/**", ".dfs.toml", ".githooks/**", ".git/hooks/**"]
max_files = 30                              # 相对 HEAD 的变更文件数上限
max_changed_lines = 900                     # 相对 HEAD 的净增删行数上限
max_stop_failures = 3                       # 连续阻断达到该次数即下达停机指令
skip_markers = ["pytest.mark.skip", "pytest.mark.skipif", "@unittest.skip", "t.Skip("]
map_max_stale_commits = 20                  # .dfs/repo-map.md 允许落后的提交数

[leak]
extra_patterns = ["INTERNAL-[0-9]{4}"]       # 追加到密钥扫描的自定义正则
```

卫生/结构门禁的**债务基线**仍保存在可被审查的 JSON 中（`data/repo_hygiene.json`、`data/repo_structure.json`），
由 `dfs-cli check --emit-baseline`（结构用 `--emit-baseline --only structure`）自动测量写入，`--ratchet-guard` 只允许基线下降。

源码行数门禁使用同一个 `data/repo_hygiene.json`（不需要时可不创建）：默认超过 500 行仅提醒，
超过 1000 行才触发 `[BLOAT]`。可将 `warn_source_lines` 改为 300 等正整数，并对确有理由的类型声明等
文件配置正整数硬上限，例如：

```json
{
  "warn_source_lines": 500,
  "max_source_lines_patterns": {"*.d.ts": 2000, "web/types.ts": 1500}
}
```

使用仓库相对路径和 `/`；完整路径精确匹配优先，其余匹配的 glob 取最严上限（按路径段匹配，`**` 不递归）。
未匹配仍使用全局 `max_source_lines`（默认 1000），不会自动豁免生成文件。
提醒不阻断、不计入 ratchet，最多展示 10 个路径；原有 LARGE、MODULE_BUDGET 等规则不变。
配置变更应单独审查。已跟踪文件暂未暂存时可运行 `dfs-cli check --mode ci --only hygiene`；
暂存后运行 `dfs-cli check --mode pre-commit --only hygiene`，不用等到 git commit。

PR 可以另外启用**按问题对比**的 Python 门禁：

```sh
dfs-cli check --mode ci --only structure --structure-base "$PR_BASE_SHA"
```

让 CI 拉取 Git 历史（GitHub Actions checkout 设 `fetch-depth: 0`），在 PR 的合并检出中传入
`github.event.pull_request.base.sha`；直接检出分支时传入与目标分支的 merge base。
比较的是两个已提交的树，不读取未提交或未跟踪文件。旧问题按路径、限定符号名或依赖边识别，
不因行号变动而重报；删除一个问题不能抵消另一个。重命名视为新位置，已超阈值的同一符号
不因数值变化而重复报告。两个树都使用基准提交的阈值，`allowed_*` 不参与比较；配置变更请单独审查。
基线缺失、不是 HEAD 的祖先，或任一树有无法解析的 Python 时，检查会失败。不加参数时全树审计读取工作区，
只在 Git 忽略根 `.dfs/` 目录且其中无跟踪项时跳过该目录，不因此跳过其他被 Git 忽略的路径。


---

## 运行态与隔离

```jsonc
// <git-dir>/dfs-state.json
{
  "schema_version": "1",        // receipt format, independent of the package version
  "tree_hash": "8f1c…",          // 最近一次测试通过时的工作区树哈希
  "target": "all",               // 验证目标摘要
  "verified_at": "2026-12-10T...",
  "fail_count": 0                 // 连续 Stop 阻断计数
}
```

- 文件位于 Git 目录内（普通仓库为 `.git/`，worktree 为其专属目录），**不进入工作区、无需 .gitignore**。
- 开启分片续跑时，已完成分片进度保存在同目录的 `dfs-run-progress.json`，验证通过后自动清除。
- 每个 `git worktree` 拥有独立回执，并行开发互不覆盖。
- 工作区相对 `HEAD` 无任何改动（含未跟踪的非忽略文件）时，`stop` 门禁直接放行，纯问答回合不会被误拦。

---

## 退出码契约

| 退出码 | 语义 |
|---|---|
| `0` | 放行：检查通过，或该操作干净完成 |
| `1` | 阻断：门禁失败、配置损坏、参数错误、环境不可用（含用法错误） |

阻断输出固定为两行形态：

```
[BLOCK] worktree does not match the last verified tree (verified=8f1c2a90bb, now=9d3e4f01cc)
[NEXT] run `dfs-cli run` to re-verify before ending the turn
```

Go 仓库也可用 `dfs-cli run ./...` 验证整个包集合并写入 Stop 回执；单包、子树或 `.go` 文件的定向测试不更新回执。若需要仓库验收回执，仍应使用 `dfs-cli run --acceptance`。

连续阻断达到 `max_stop_failures`（默认 3）时：

```
[BLOCK] … — 3 consecutive blocks
[NEXT] do not modify files again; stop and report the blocker to the user now.
```

---

## Agent 侧最小规则（一句话）

> 每轮结束前，工作区有任何改动就跑一次 `dfs-cli run`；红了就修，不要跳过测试，也不要改 `.dfs.toml`、钩子或 CI 配置，连续三次被拦就停下来向用户汇报。

---

## 与 `defensive-skills` 的关系

`defensive-skills` 负责语义层的意图路由与渐进式披露，`dfs-cli` 只负责执行层的机械门禁与回执。
v4.2.0 已移除账本状态机，技能侧不应再调用 `ledger` / `gate` / `verify-stop` / `ship` / `bench` / `repo *` 等命令。

---

## 配套项目与许可证

- **配套技能集**：[`ROM4n2/defensive-skills`](https://github.com/ROM4n2/defensive-skills)
- **许可证**：MIT License，见 [`LICENSE`](LICENSE)
