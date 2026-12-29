---
title: "ADR-0008: 默认自动准入、混合/嵌套诚实阻断与可信增量演进契约"
date: 2026-12-29
status: accepted
decision-makers: defensive-cli maintainers
---

# ADR-0008：默认自动准入、混合/嵌套诚实阻断与可信增量演进契约

> **修补关系**：本 ADR 修订 [ADR-0006](0006-impact-selection-and-trusted-cache.md) 与 [ADR-0007](0007-multilang-impact-selection-and-cache.md) 中的 **opt-in 默认策略**，将其演进为单根明确仓库下的**零配置默认自动准入（`mode = "auto"`）**；其余 `#103`/`#104` 失效红线、诚实分层回执、`baseline_tree` 锚定、黑盒适配器禁止单文件缓存及全量环境默认原则（`#115`）全部保留。
> **架构约束**：遵循 [docs/ARCHITECTURE.md](../ARCHITECTURE.md) 四层单向依赖、单文件 500 行防膨胀红线与 Reuse-First 复用阶梯。

## 1. Context and Problem Statement

`ADR-0006` 与 `ADR-0007` 已分别在 Go 与多语言（Vitest `>=3`、Jest、`pytest`）仓库上落地了可信影响选测与有界增量缓存，但截至 `v5.2.2` 仍存在五项制约默认可用性与工程可观测性的结构性缺口：

1. **Opt-in 门槛掩盖了核心收益**：未显式编写 `[tests.impact]` 的单根 Go / `pytest` / Vitest(`>=3`) / Jest 仓库无法默认启用 Tier 1 整树全量 LRU 缓存与 Tier 2 锚定影响选测；但若直接盲目改为默认开启，又会放大两类安全隐患——混合/嵌套仓跑偏一侧签发虚假 `all`，以及零配置仓缺少显式 `triggers` 时漏跑跨进程 E2E/集成测试。
2. **混合/嵌套仓库的默认范围不诚实**：缺少显式 `[tests].command` 时，若仓库根目录存在多个生态标记（含 `Cargo.toml`、Gradle、Maven、.NET 等）或存在未覆盖的嵌套子项目，旧行为可能仅发现并执行其中一侧测试却签发 `all` 回执，制造静默假绿。
3. **常规运行统计挤占异常事件缓冲**：`dfs-cli-events.jsonl` 是固定容量（50 条 / 32 KiB）的异常与摩擦环形缓冲；若把每次常规 `run` 的命中率、耗时与回退统计写入其中，会迅速驱逐真正需要关注的异常记录（如 `corrupt_state_discarded`、`cleanup_incomplete`、`unmatched_diff_runner`）。
4. **热路径重复 Git 子进程开销与 Windows 环境键大小写失配**：单次门禁与 `run` 生命周期存在可消除的重复 Git spawn（根目录解析、同树哈希重算、`go.mod` replace 重复探测）；同时 `internal/reuse/env_fingerprint.go` 在 `v2` 全量环境策略下未消除 Windows 环境键大小写差异（如 `Path` vs `PATH`），且诊断字段仅含 4 个粗粒度哈希（`PolicyHash`/`CommandHash`/`ToolsHash`/`EnvHash`），难以在不泄露键名/值的前提下定位环境漂移类别。
5. **跨 linked worktree 共享缓存缺少实证门槛与隔离边界**：多 Agent 并行工作树若贸然共享回执或可变状态，将直接破坏 `#103` 隔离与 linked-worktree 树哈希契约（参见 `internal/git/tree_test.go`）。

## 2. Decision Drivers

- **默认安全优先（Fail-Closed First）**：宁可阻断或回退全量，也绝不跑偏一侧签发虚假 `all`，绝不漏跑零配置仓中的跨进程/集成风险测试。
- **诚实观测且零隐私泄露**：常规性能/命中统计必须与异常事件流隔离，受硬字节上限约束，且绝不持久化或输出环境变量名、值、源码片段、原始参数或文件路径。
- **零安全妥协的性能优化**：热路径去重不得削弱真实索引零污染、bad index fail-closed 及 linked-worktree 隔离等既有不变量。
- **循证演进与克制范围**：跨工作树缓存须先由 PR-4 实测数据把关；重型测试分层（P1）与自定义 LPT/DAG 调度器（P2）明确延后，保持单二进制轻量定位。
- **反腐化模块化**：所有新增能力按职责落入独立同级文件，严守四层 DAG 与单文件 500 行红线，零新增第三方 Go 依赖。

## 3. Considered Options

### 决策 1：默认自动准入（修补 ADR-0006/0007 opt-in 默认）
- **Option 1A（采用）**：引入可选 `[tests.impact].mode = "auto" | "on" | "off"` 与 `EnabledSet` 语义；**省略 `enabled` 与 `mode` 默认等于 `mode = "auto"`（`AutoMode = true`, `Reviewed = false`）**。在无歧义单根 Go / `pytest` / Vitest(`>=3`) / Jest 仓库上，裸跑 `dfs-cli run` 自动启用 Tier 1 整树全量 LRU 缓存（`FullEntries`）与 Tier 2 锚定影响选测（`baseline_tree -> worktree`）。显式 `[tests.impact].enabled = false` 或 `mode = "off"` 关闭自动准入；`enabled = true` 或 `mode = "on"` 标记已审阅显式配置（`Reviewed = true`）。相互矛盾的组合（如 `enabled = false` + `mode = "on"` 或 `enabled = true` + `mode = "off"`）视为永久配置错误，阻断退出 `1`。
  - **Pros**：开箱即享秒级增量反馈与整树复用，同时保留仓库显式关闭或接管的完整逃生阀；零配置首次建立 `baseline_tree` 视为正常初始化，不向 `dfs-cli-events.jsonl` 刷入噪声 `impact_fallback`，也不破坏高信噪比输出契约。
  - **Cons**：必须同步落实 Q1（混合/嵌套阻断）与 Q2（自动可疑守卫）作为默认自动准入的安全底座。
- **Option 1B（弃用）**：继续维持 opt-in 默认，要求每个仓库手动添加 `[tests.impact] enabled = true`。
  - **Pros**：对存量零配置仓零行为变化。
  - **Cons**：绝大多数新仓与 Agent 工作树无法获得增量缓存与选测收益，也无法解决混合/嵌套仓静默跑偏问题。

### 决策 2（Q1）：混合/嵌套仓库策略
- **Option A（采用 — Fail-Closed Mixed/Nested Block）**：在**未显式配置 `[tests].command`** 时，只要仓库出现以下任一情况，裸跑 `dfs-cli run` **必须阻断退出 `1`**（输出 `[BLOCK]` 列出检出的生态/嵌套路径，`[NEXT]` 指向 `dfs-cli inspect --toml`、`[tests].command` 或 `dfs-cli run <target>`）：
  - 根目录存在多个生态标记（含 `Cargo.toml`、`build.gradle`、`build.gradle.kts`、`settings.gradle`、`settings.gradle.kts`、`pom.xml`、`*.sln`、`*.csproj`）；
  - 存在未被覆盖的嵌套子项目清单。
  - **明确豁免（不阻断，走全量且不启用自动影响选测）**：
    1. 显式配置了 `[tests].command` 的仓库；
    2. 仅包含 `go.mod` 的纯多模块 Go 仓库；
    3. 单根 `go.mod` 且仅含普通 `.kt`/`.txt` 等非清单文件的仓库。
  - **Pros**：彻底堵死“多语言仓库只跑一侧却签发虚假 `all`”的安全漏洞，且不破坏既有纯多模块 Go 与显式命令合同测试。
  - **Cons**：少数未配置 `[tests].command` 的历史混仓在升级后会被明确阻断，需要补充显式命令或指定目标运行。
- **Option B（弃用）**：混仓/嵌套仓不阻断，仅静默回退到单一检测到的运行器并签发 `all`。
  - **Pros**：表面无阻断。
  - **Cons**：直接产生虚假 `all` 回执，违背 fail-closed 原则。

### 决策 3（Q2）：零配置自动可疑测试守卫（Auto-Suspect Guard）
- **Option A（采用）**：在零配置自动模式（`!Reviewed`）下，**一旦发生生产代码改动（非纯测试改动）**，自动强制纳入以下高风险隐式依赖测试单元，并统一标记为不可缓存（`Cacheable: false`）：
  - **Go**：`TestImports`/`XTestImports` 直接导入 `os/exec` 的包，或路径段匹配 `e2e`/`integration` 的包；
  - **Python**：AST 检出 `subprocess`/`os.system`/`os.popen` 调用（`SubprocessRisk`）的测试文件，或路径段匹配 `e2e`/`integration` 的测试文件；
  - **Node（Vitest/Jest）**：路径段匹配 `e2e`/`integration` 的测试文件。
  - 若叠加守卫后的受影响比例超过 `0.6`（`DefaultMaxAffectedRatio`），立即回退真实全量 `all`。显式审阅配置（`Reviewed = true`）继续由仓库自身 `triggers`/`always_run` 契约全权负责。
  - **Pros**：零配置场景下默认兜住最常见的跨进程/E2E 隐式边，无需依赖仓库预先手写 `triggers`。
  - **Cons**：在包含大量 `os/exec` 或 `subprocess` 测试的仓库里，自动模式会更保守地扩大实跑集合或回退全量；维护者审阅后可通过显式 `enabled = true` / `mode = "on"` 精细配置。
- **Option B（弃用）**：零配置自动模式下不做任何跨进程风险启发式强拉，完全依赖用户手写 `triggers`。
  - **Pros**：选中集合更小、更快。
  - **Cons**：零配置仓库修改被子进程调用的生产代码时极易静默漏测 E2E/CLI 集成测试。

### 决策 4（B）：独立有界运行观测（`dfs-run-stats.json` + `inspect --stats`）
- **Option B（采用）**：在 `<git-dir>/dfs-run-stats.json` 维护独立的 Schema v1 有界统计文件（硬上限 **`<= 64 KiB`**，经 `internal/fsio` 原子替换），并提供严格只读的 `dfs-cli inspect --stats` 视图：
  - **结构边界**：累计计数（`total_runs`/`passed`/`blocked`/`canceled`/`timed_out`）、策略分布（`full_executed`/`full_reused`/`impact_executed`/`impact_mixed`/`impact_reused`/`scoped_executed`/`scoped_no_tests`/`targeted`/`acceptance`）、固定白名单回退分类计数 `fallback_counts`（枚举键，如 `missing_baseline`/`env_changed`/`tools_changed`/`command_changed`/`policy_changed`/`shared_path`/`unowned_file`/`delete_or_rename`/`ratio_exceeded`/`mixed_or_nested`/`fresh_flag`/`ci_env`/`other`）、单元累计（`units_planned_total`/`units_executed_total`/`units_reused_total`），以及最大 32 条环形 `recent`（含阶段耗时 `git_hash`/`probe`/`select`/`exec` 毫秒数）。
  - **隔离与降级**：绝不将常规运行统计写入 `dfs-cli-events.jsonl`，保证异常事件永不被驱逐；文件损坏或超限时安全丢弃，绝不阻塞 `run` 或 `stop`。
  - **只读与呈现边界**：`inspect --stats` 即使在 `.dfs.toml` 解析失败时也可工作，绝不修改 `dfs-state.json`、索引或统计文件，明确标注为只读诊断而非验收证据，且**永不出现在 `dfs-cli receipt --markdown` 中**。
  - **严格隐私红线**：schema 与输出中**零环境变量名、零环境变量值、零源码片段、零原始命令参数（raw argv）、零文件路径**。
  - **Pros**：可量化真实仓库的复用率、选测率、回退根因分布与阶段耗时瓶颈，同时不污染异常流与回执文本。
  - **Cons**：`<git-dir>/` 增加一个受控的小文件（上限 64 KiB）。

### 决策 5（E）：零安全妥协的热路径 Git 去重
- **Option E（采用）**：在不削弱任何既有安全不变量的前提下消除冗余子进程 spawn：
  - 复用 `ResolveRepoContext` 结果，避免跨步骤重复解析仓库根与 `<git-dir>`；
  - 复用 `WorktreeTreeHashForRoot` 与**同树作用域短路（same-tree scope short-circuit）**，消除单次运行内对未变工作树的重复树哈希计算；
  - 优化 `go.mod` `replace` 检查，避免无变化路径的重复扫描；
  - 引入受控的 `WorktreeSnapshotSession`，在单次执行会话内安全复用只读快照事实，**严格保留 `internal/git/tree_test.go` 全部既有不变量**（真实索引零改动、committed-then-excluded、staged-ignored-new、工作树内容语义、bad index fail-closed 及 linked-worktree 隔离）。
  - **Pros**：降低 CLI 自身调度开销，且每项优化均有既有契约测试背书。
  - **Cons**：需严格控制会话生命周期，禁止跨修改点或跨命令持久化缓存快照会话。

### 决策 6（C1）：Windows 环境键大小写修复与 7 类公开漂移哈希（Policy v3）
- **Option C1（采用）**：
  - **保持 `#115` 全量环境默认**：未显式声明 `[tests.cache].env_keys` 时仍哈希 100% 环境变量，强制保留工具链/运行时/CI/locale 关键键。
  - **升级策略域至 `policy v3`**：修复 Windows 下 full-env 模式的环境键大小写失配（如 `Path` vs `PATH`），对大小写不敏感平台规范化键名匹配与排序，避免伪 `env_changed` 失效，并借策略域版本递增（`v2 -> v3`）使旧键安全失配重建。
  - **扩展 7 个公开的纯类别漂移哈希（category-only drift hashes）**：在既有诊断组件哈希（`PolicyHash`/`CommandHash`/`ToolsHash`/`EnvHash`）之外，按固定公开类别输出纯摘要哈希，用于无泄露定位环境漂移来源；这些哈希**仅作诊断用途，绝不参与缓存命中授权**，且严禁暴露任何环境变量名或值。
  - **Pros**：根治 Windows 跨会话无害大小写差异导致的缓存雪崩，同时大幅提升 `env_changed` 可诊断性且保持 `#115` 安全强度。
  - **Cons**：升级后首次运行因策略域 `v2 -> v3` 切换会重建一次基线（属于预期一次性成本）。

### 决策 7（D）：跨 linked worktree 的 Go 不可变 CAS（由 PR-4 实测把关）
- **Option D（采用 — Gated Opt-In）**：**不直接默认开启**；必须先基于 PR-4 的真实多工作树实测数据（经 `dfs-run-stats.json` / `inspect --stats` 量化命中率、节省耗时与磁盘开销）确认净收益为正后，才按 opt-in 方式开放：
  - **范围限定**：仅限 **Go 适配器**、显式 opt-in；
  - **存储边界**：不可变内容寻址缓存（CAS）位于 `<git-common-dir>/dfs-cas/v1/`；
  - **严格按工作树隔离**：回执（`dfs-state.json`）、锁、pending 状态与失效记录（`#103`）**严格保持 per-worktree（`<git-dir>/`）**，跨工作树绝不共享任何可变回执或失效状态，且损坏/缺失/校验不匹配一律 fail-closed 回退实跑。
  - **Pros**：既为多 Agent 并行工作树预留了可信加速路径，又通过实测门槛与严格隔离避免过早复杂度和跨树状态污染。
  - **Cons**：Node/Python 暂不纳入跨工作树 CAS；启用前需先完成 PR-4 数据采集与评估。

## 4. Decision Outcome

正式采纳 **Option 1A + Q1 Option A + Q2 Option A + B + E + C1 + D（PR-4 实测把关）**，并按独立 PR 分波次落地（严守四层 DAG 与单文件 500 行线）：

- **PR-0（本 ADR）**：`docs/adr/0008-default-auto-impact-and-trusted-incremental.md` 与 `docs/adr/README.md` 索引更新。
- **PR-1（默认自动准入 + Q1 + Q2）**：`internal/config/impact_config.go`、`internal/config/inspect.go`、`internal/testplan/discover.go`、`internal/testplan/admission.go`、`internal/testplan/impact_suspect.go`、`internal/testplan/impact_python_graph.go`、`internal/audit/structure/`、`internal/storage/impact_baseline.go`、`internal/run/admission.go`（以及 `run.go`/`impact_run.go`/`impact_node.go`/`impact_python.go` 薄钩子）与 `FEATURES.md`。
- **PR-2（观测 B）**：`internal/storage/run_stats.go`、`internal/run/run_stats.go`、`internal/run/inspect_stats.go` 与 `internal/cli/` 薄分发钩子。
- **PR-3（热路径 E + 环境指纹 C1）**：`internal/git/`（受控 `WorktreeSnapshotSession`、`ResolveRepoContext`/`WorktreeTreeHashForRoot` 去重）、`internal/reuse/env_fingerprint.go` 与 `internal/reuse/fingerprint_parts.go`（`policy v3` Windows 键大小写修复 + 7 类公开纯类别漂移哈希）。
- **PR-4（实测评估与门控 D）**：基于 PR-2 真实观测数据评估跨工作树 Go-only opt-in `<git-common-dir>/dfs-cas/v1/` 方案是否启动实施。

## 5. Consequences and Trade-offs

- **Positive**：
  - 单根明确仓库无需额外配置即可默认获得 Tier 1 整树缓存与 Tier 2 锚定影响选测；
  - 混合/嵌套仓的虚假 `all` 风险被机械化阻断，零配置跨进程/E2E 风险由 Auto-Suspect 守卫兜底；
  - 常规统计与异常事件流彻底解耦，隐私边界与只读契约清晰可验；
  - 热路径去重与 Windows 大小写修复同时降低无谓开销和伪失效。
- **Negative & Mitigations**：
  - 未显式配置 `[tests].command` 的混仓/嵌套仓升级后会退出 `1`（**缓解**：`[BLOCK]`/`[NEXT]` 直接给出检出清单和 `dfs-cli inspect --toml`/`[tests].command` 迁移引导，且豁免纯多模块 Go 与显式命令仓库）；
  - 零配置 Auto-Suspect 在子进程测试密集的仓内可能更频繁回退全量（**缓解**：阈值 `0.6` 透明可观，经审阅后可切换显式 `enabled = true`/`mode = "on"`）；
  - `policy v3` 切换会造成一次预期基线重建（**缓解**：一次性动作，之后跨大小写键环境更稳定）。
- **Compliance Guardrails**：
  - 架构守卫：`go test -count=1 ./tests/architecture` 强制校验四层 DAG 与无跨应用包导入；
  - PR-1 回归矩阵：混合/嵌套阻断、纯多模块 Go 与显式 `[tests].command` 豁免、Auto-Suspect 强拉 `os/exec`/`subprocess`/`e2e` 与 `> 0.6` 回退、`enabled = false`/`mode = "off"` 关闭、矛盾配置阻断、首次建基线不污染 `dfs-cli-events.jsonl`、`unmatched_diff_runner` 在自动模式下仍正常触发；
  - PR-2 回归矩阵：60 次运行不驱逐异常事件、`dfs-run-stats.json <= 64 KiB`、零秘密/键名/参数/路径泄露、`inspect --stats` 严格只读且不入 `receipt --markdown`、损坏文件不阻塞 `run`/`stop`；
  - PR-3 回归矩阵：保留 `internal/git/tree_test.go` 全部不变量、Windows `Path`/`PATH` 同义不伪失效、7 类纯类别漂移哈希无泄露且不授权缓存命中。

## 6. Four Known Defect Classes Pre-Check

1. **Error-classification width**：
   - `enabled` 与 `mode` 矛盾、非法 `mode`、未知 TOML 键 → **永久配置错误，阻断退出 `1`**；
   - 无显式 `[tests].command` 时的混合根生态或未覆盖嵌套子项目 → **明确门禁阻断退出 `1`（`[BLOCK]` + `[NEXT]`）**，绝不静默跑偏；
   - 零配置首次缺少 `baseline_tree` → **正常初始化**，不记异常 `impact_fallback`、不刷噪声 `[NOTE]`；
   - `dfs-run-stats.json` 损坏/超限/写入失败 → **安全丢弃并降级忽略**，绝不阻塞 `run` 或 `stop`；
   - `Auto-Suspect` 后比例 `> 0.6`、共享路径、删除/重命名、工具链或环境漂移 → **安全回退全量 `all`**。
2. **Cancelled-context teardown**：
   - 选测或执行被取消/超时时，仍经 `internal/process` 独立非取消上下文回收子进程树并完成 `#103` 缓存失效与 `last_failed_units` 落盘；
   - `dfs-run-stats.json` 记录 `canceled`/`timed_out` 统计时使用同步有界本地原子写，不依赖已取消的 `ctx`，且绝不签发回执或写入通过缓存；
   - `WorktreeSnapshotSession` 在返回前强制释放且不保留跨取消边界的残留句柄或索引修改。
3. **Progress semantics**：
   - 保持 `ADR-0006`/`ADR-0007` 绝对覆盖语义（`all` vs `impact:<ran>/<total>`、`source: executed|reused|mixed`、锚定 `baseline_tree`）；
   - `inspect --stats` 报告累计与近期（最多 32 条）真实计划/实跑/复用单元数及阶段毫秒数，显式注明“只读诊断、非验收证据”；
   - 零配置 Auto-Suspect 强制纳入的单元在统计与回执中按实跑计数，绝不冒充缓存复用。
4. **One rule, two implementations**：
   - 生态与外国清单标记（`Cargo.toml`/Gradle/Maven/.NET）由 `internal/config/inspect.go` 与 `internal/testplan/discover.go` 协同复用单一清单定义，准入决策唯一归属 `internal/testplan/admission.go`；
   - `Auto-Suspect` 风险识别唯一归属 `internal/testplan/impact_suspect.go` 与 `internal/audit/structure/` 的 Python AST 检查（复用 ADR-0004 `grove`），禁止在 `run` 层复制启发式规则；
   - 回退原因到 `fallback_counts` 枚举键的映射唯一归属 `internal/run/run_stats.go` 的白名单分类器；
   - 环境规范化、策略域 `v3` 与 7 类公开漂移哈希唯一归属 `internal/reuse/env_fingerprint.go` 与 `internal/reuse/fingerprint_parts.go`。

## 7. Out of Scope / Deferred

以下能力明确不纳入本次 P0 波次实施范围：
- **P1 重型测试分层（Heavy-Test Tiering）**：按历史耗时将长尾重型测试拆层调度；
- **P2 LPT / DAG 自定义调度器**：超越原生 runner 并发能力（`go test -p/-parallel` 等）的自研任务图调度器；
- **跨工作树 Go CAS（D）的默认启用与非 Go 扩展**：PR-4 实测数据未达正收益结论前保持关闭，即使开启也仅限 Go opt-in；
- **继承自 ADR-0007 的后续边界**：V3 轻量级 Python 动态边采集器、Node monorepo `workspaces` 自动影响选测、重型自研测试运行时 / 常驻 daemon、跨机器远程缓存服务端。
