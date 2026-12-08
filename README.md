<div align="center">

# defensive-cli (`dfs-cli`)

**面向 AI 编码代理的确定性工程治理、契约账本与 Fail-Closed 钩子运行时**

[![Version](https://img.shields.io/badge/version-v4.1.0-blue?style=flat-square)](https://github.com/ROM4n2/defensive-cli/releases/tag/v4.1.0)
[![Changelog](https://img.shields.io/badge/changelog-v4.1.0-lightgrey?style=flat-square)](CHANGELOG.md)
[![Python](https://img.shields.io/badge/python-3.11%2B%20%7C%20Zero%20External%20Deps-3776AB?style=flat-square&logo=python&logoColor=white)](https://www.python.org/)
[![License](https://img.shields.io/badge/license-MIT-green?style=flat-square)](https://opensource.org/licenses/MIT)
[![Companion](https://img.shields.io/badge/companion-defensive--skills-6e40c9?style=flat-square)](https://github.com/ROM4n2/defensive-skills)

**简体中文** | [English](README.en.md)

</div>

> [!NOTE]
> **双层协同生态**：`defensive-cli`（`dfs-cli`）是 [**`ROM4n2/defensive-skills`**](https://github.com/ROM4n2/defensive-skills) 的确定性执行运行时。
> - **独立使用（Standalone）**：在任意仓库中直接运行 `dfs-cli`，获取 Fail-Closed Git 钩子、暂存区/推送防泄漏扫描、契约账本、DDL 锁风险检查与仓库卫生门禁。
> - **完整联动（Paired Mode）**：搭配 [`defensive-skills`](https://github.com/ROM4n2/defensive-skills)（`dfs-spec`、`dfs-plan`、`dfs-exec`、`dfs-debug`、`dfs-review`、`dfs-repo`、`dfs-ship`、`dfs-handoff`、`dfs-interview`），为 AI 编码代理强制执行端到端的需求、计划、TDD 与审查契约。

---

## 为什么选择 `defensive-cli`？

纯提示词（Prompt-only）工作流依赖代理的“自觉遵守”，在长上下文或复杂多文件改动中极易发生范围漂移、虚假绿灯与敏感信息泄漏。`dfs-cli` 将约束下沉为退出码（Exit Code）驱动的确定性运行时：

| 对比维度 | 纯提示词代理工作流 | DFS v4.0 确定性 Harness (`dfs-cli`) |
|---|---|---|
| **改动范围控制（Scope Enforcement）** | 仅靠口头约定，代理常顺手修改计划外文件 | 基于 `<base_sha>..HEAD`、暂存区、工作区与未跟踪文件的白名单校验（关闭重命名折叠，源/目标路径双检），越界即退出 `2` |
| **测试完整性与防假绿（Anti-False-Green）** | 代理可能“自测通过”或跳过失败用例后继续提交 | `gate` 绑定 `HEAD^{tree}`、`content_sha` 与 `dirty` 状态；`eval-pass` 要求 `--commit` 可达且树哈希与洁净回执一致 |
| **分支与状态机（Branch & State Machine）** | 状态散落在对话历史中，跨会话易丢失或误写主分支 | 集中管理于未跟踪私有区 `.dfs/ledger.json`（默认 `passes: false`），精确校验 `ledger.branch`，`rework_count >= rework_limit` 触发退出 `3` |
| **Git 钩子链式接管（Git Hook Chaining）** | 覆盖已有钩子或静默跳过，缺少健康审计 | 支持 `overlay`（保留并串联 `.dfs/upstream-hooks.json` 上游钩子）与 `owned` 两种模式，且对不可执行或孤立钩子 Fail-Closed |
| **密钥与路径泄漏防护（Leak Prevention）** | 依赖人工肉眼检查，易漏出密钥、PII 或本机绝对路径 | `leak-check --staged` 与 `--push` 结合时间预算与允许清单，拦截密钥、凭证、本机路径及容器/归档泄漏 |

---

## 系统架构

`defensive-skills` 负责语义层的意图路由与渐进式披露，`dfs-cli` 负责执行层的状态机、门禁回执与 Git 钩子拦截：

```mermaid
flowchart LR
    Skills["defensive-skills<br/>(Intent Routing &amp; Progressive Disclosure)"] <-->|"JSON / Exit Codes (0,1,2,3)"| CLI["dfs-cli Runtime"]

    subgraph CLI ["dfs-cli Deterministic Harness"]
        direction TB
        Ledger[".dfs/ledger.json<br/>State Machine &amp; Branch Lock"] --> Scope["&lt;base_sha&gt;..HEAD + Worktree<br/>files_allow Scope Guard"]
        Scope --> Gate["gate &amp; eval-pass<br/>HEAD^{tree} Content-Bound Receipt"]
        Gate --> Hooks["Fail-Closed Git Hooks<br/>(owned / overlay) &amp; leak-check"]
    end
```

---

## 5 分钟快速上手

### 1. 安装（Python 3.11+，零外部运行时依赖）

```bash
# 使用 uv 全局安装到 PATH
uv tool install git+https://github.com/ROM4n2/defensive-cli

# 或从本地克隆以可编辑模式安装（开发推荐）
git clone https://github.com/ROM4n2/defensive-cli.git
cd defensive-cli
uv tool install --editable .

# 验证安装
dfs-cli --version
dfs-cli --help
```

### 2. 初始化仓库治理与防泄漏钩子

```bash
# 初始化 Fail-Closed Git 钩子与治理配置（默认 overlay 模式，保留现有钩子）
dfs-cli repo init

# 只读审计钩子链，并在临时沙箱执行合成密钥拦截探针
dfs-cli repo doctor --verify

# 手动扫描暂存区或待推送提交中的密钥、本机路径与 PII
dfs-cli leak-check --staged
dfs-cli leak-check --push
```

### 3. 驱动里程碑契约账本

```bash
# 在隔离分支初始化 .dfs/ledger.json（默认 passes: false）
dfs-cli ledger init --milestones m1,m2 --branch feat/my-feature --test-cmd "pytest -q"

# 启动里程碑、运行 0-token 机械门禁并记录只读评估结论
dfs-cli ledger start --milestone m1
dfs-cli gate --milestone m1
dfs-cli ledger eval-pass --milestone m1 --verdict PASS --commit <head-sha>

# 校验 Stop 钩子就绪状态并封存已完成的账本
dfs-cli verify-stop
dfs-cli ledger close
```

> [!IMPORTANT]
> 所有运行时状态均存放在 `.dfs/` 私有目录（通过 `.git/info/exclude` 隔离，**不会**写入项目 `.gitignore` 或被 Git 跟踪），确保公共仓库保持零污染。

---

## CLI 命令矩阵

与 `CLI-CONTRACT.md` 保持严格同步的完整命令参考（全部支持 `-C <dir>` 全局目录切换）：

| 命令域 | 命令与核心参数 | 消费方 | 核心职责 | 退出码 |
|---|---|---|---|---|
| **Ledger** | `dfs-cli ledger init (--spec-json \| --milestones --branch --files-allow --test-cmd [--gate-cmd] [--force])` | `dfs-plan`, `dfs-exec` | 初始化 `.dfs/ledger.json`；若已有已封存账本则自动归档至 `.dfs/archive/`，活跃未完成账本默认拒绝覆写 | `0` / `1` / `2` |
| **Ledger** | `dfs-cli ledger start --milestone <id> [--reset-base --reason "<text>"]` | `dfs-exec` | 要求洁净工作区；锁定不可变 `base_sha`（仅 `--reset-base --reason` 可显式重置并审计） | `0` / `2` |
| **Ledger** | `dfs-cli ledger amend-scope --milestone <id> --add-files <paths>` | `dfs-exec` | 显式扩展 `files_allow` 白名单；无新增则为 `[NOOP]`，修改已通过里程碑会重置评估状态 | `0` / `2` |
| **Ledger** | `dfs-cli ledger eval-pass (--milestone <id> \| --all) --verdict PASS --commit <sha>` | `dfs-exec`, `dfs-review` | 记录只读评估结论；`--all` 校验洁净 `branch_gate.tree_hash` 并批量标记全部里程碑通过 | `0` / `1` / `2` |
| **Ledger** | `dfs-cli ledger pause\|resume\|status\|close\|reset` | `dfs-exec`, `dfs-handoff`, `dfs-review` | 暂停里程碑、恢复上下文、查看 JSON/文本状态、封存已完成账本（`close`）或重置 | `0` / `1` / `2` |
| **Gate** | `dfs-cli gate (--milestone <id> \| --all)` | `dfs-exec`, `dfs-review` | 校验分支与 `files_allow`（`--all` 要求洁净工作区并校验全部分支变更并集）；失败写入 `.dfs/logs/` | `0` / `1` / `2` / **`3`** |
| **Stop Hook** | `dfs-cli verify-stop [--ci] [--hook-stdin]` | `dfs-exec` | Fail-Closed 拦截未验证的脏工作区或未通过的活跃里程碑（`--ci` 将阻断映射为 `1`） | `0` / `2` (`1`) |
| **Repo** | `dfs-cli repo init [--target] [--mode overlay\|owned] [--dry-run] [--no-gates] [--adopt \| --force-hook] [--take-hooks-path]` | `dfs-repo` | 部署 Git 钩子与治理门禁；拒绝在子目录直接初始化 | `0` / `2` |
| **Repo** | `dfs-cli repo doctor [--target] [--mode auto\|overlay\|owned] [--verify]` | `dfs-repo` | 只读审计钩子链与工具能力（`--verify` 在沙箱验证密钥拦截） | `0` / `1` / `2` |
| **Repo** | `dfs-cli repo emit-ci --provider github` / `emit-checks` | `dfs-repo` | 向 `stdout` 输出可审查的 GitHub CI 门禁或可 source 的 shell 检查脚本 | `0` / `2` |
| **Repo** | `dfs-cli repo hygiene\|structure [--staged \| --all] [--emit-baseline] [--ratchet-guard] [--json] [--explain]` | `dfs-repo` | 文件卫生（大小/行预算/本机路径/冲突标记/EOL/AST）与全图 Python AST 结构门禁 | `0` / `1` / `2` |
| **Repo** | `dfs-cli repo scan --scan-dir <dir> [--no-check-defects] [--fail-fast] [--banned-pattern <re>]` | `dfs-repo` | 静态缺陷（如 `VACUOUS_TEST`）与硬编码本机路径扫描（0 目标退出 `2`） | `0` / `1` / `2` |
| **Repo** | `dfs-cli repo map-status [--target] [--max-stale-commits 20]` | `dfs-repo` | 检查 `.dfs/repo-map.md` 的 `generated_at_sha` 距 `HEAD` 的提交偏移 | `0` / `1` / `2` |
| **Anti-Leak** | `dfs-cli leak-check (--staged \| --push) [--allowlist .dfs/leak-allowlist] [--budget-s 180]` | `dfs-repo` | 拦截密钥、凭证、本机路径与敏感文件名/魔数（`--push` 读取 pre-push stdin 引用） | `0` / `1` / `2` |
| **Ship** | `dfs-cli ship ddl-lint <sql_file> [--dialect auto\|mysql\|postgres]` | `dfs-ship` | 静态扫描 MySQL/Postgres DDL 锁风险与 Expand/Contract 规范 | `0` / `1` / `2` |
| **Ship** | `dfs-cli ship changelog --version <X.Y.Z> [--write] [--version-file <path>]` | `dfs-ship` | 基于 Conventional Commits 生成变更日志草稿（默认 dry-run） | `0` / `2` |
| **Bench** | `dfs-cli bench [--dir] [--lang auto\|go\|python\|cpp] [--race] [--bench <pattern>]` | `dfs-debug` | 多语言基准测试与数据竞争（`-race`）检测运行器 | `0` / `1` / `2` |
| **Handoff** | `dfs-cli handoff rotate\|verify [--target]` | `dfs-handoff` | 原子轮转 `.dfs/handoff.md` -> `.dfs/handoff.prev.md` 并校验 `head_sha` 与排除状态 | `0` / `1` / `2` |

---

## 严格退出码契约（Exit Code Matrix）

| 退出码 | 语义 | 契约规则 |
|---|---|---|
| `0` | **Clean Pass** | 所有检查通过或操作 cleanly 完成。 |
| `1` | **Deterministic Violation** | 门禁失败、结构/卫生违规、仓库地图过期、高危 DDL 锁风险或审计缺口，附带可定位的 `stderr` 诊断。 |
| `2` | **Environment / Policy Block** | 参数错误、配置或账本损坏/缺失、分支不匹配（`[BRANCH_MISMATCH]`）、越界修改（`[SCOPE_VIOLATION]`）或 `verify-stop` 阻断；策略阻断**不**增加 `rework_count`。 |
| `3` | **Hard Mechanical Escalation** | 仅由 `dfs-cli gate --milestone <id>` 在验证失败次数达到 `rework_count >= rework_limit`（默认 `2`）时触发，强制升级人工或架构重审。 |

---

## 配套项目与许可证

- **配套技能集**：[`ROM4n2/defensive-skills`](https://github.com/ROM4n2/defensive-skills) — 9 个面向编码代理的正交 Markdown 技能（`dfs-spec`、`dfs-plan`、`dfs-exec`、`dfs-debug`、`dfs-review`、`dfs-repo`、`dfs-ship`、`dfs-handoff`、`dfs-interview`）。
- **许可证**：MIT License，见 [`LICENSE`](LICENSE)。
