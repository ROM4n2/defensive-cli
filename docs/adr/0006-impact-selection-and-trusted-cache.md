---
title: "ADR-0006: 智能选测、诚实分层回执与可信增量缓存契约"
date: 2026-12-24
status: accepted
decision-makers: defensive-cli maintainers
---

# ADR-0006：智能选测、诚实分层回执与可信增量缓存契约

> **前置实证**：上游源码与依赖复用评估见 [Research Brief (2026-12-24)](../specs/2026-12-24-impact-selection-and-cache-research.md)。
> **架构约束**：遵循 [docs/ARCHITECTURE.md](../ARCHITECTURE.md) 四层单向依赖、单文件 500 行防膨胀红线与 Reuse-First 复用阶梯；与 [ADR-0005](0005-next-wave-scoped-testing-concurrency-and-reuse.md) 的 `[tests.scopes]` 正交共存。

## 1. Context and Problem Statement

`v5.0.1` 已落地 `#39` 静态路径选测（`[tests.scopes]`）与 `#99` Go 依赖影响影子探针（`dfs-cli inspect --impact`，warm ~208ms），但日常研发仍面临两项核心瓶颈：

1. **生产代码改动仍被迫全量回归**：`[tests.scopes]` 仅安全覆盖文档与包内 `*_test.go`；一旦修改任意生产 `.go` 文件（如 `internal/output/heartbeat.go`），裸跑 `dfs-cli run` 立即回退全量测试。`#99` 影子探针缺少两块关键拼图——**已验证旧图/工具链指纹持久化**与**跨进程/非导入边（如 `tests/e2e`）显式声明**——因此故意无法授权窄跑。
2. **整树缓存过脆且易与环境噪声冲突**：`reuse_full` 仅支持整棵工作树字节级未变时复用，且直接哈希完整 `os.Environ()`，跨终端/跨 Agent 会话极易失配；与此同时，若为提高命中率而盲目忽略环境变量，又会触发 `#103` 式测试环境开关假绿。
3. **前置安全红线**：`#103`（同树重跑失败后旧回执仍使 Stop 放行）与 `#104`（Go/Node 零用例仍签发 `all`）的修复是本契约不可妥协的硬前置——任何选测与增量缓存都必须建立在“失败必失效”与“正向非零用例证明”之上，绝不放大假绿。

## 2. Decision Drivers

- **日常效率与 fail-closed 可信度并重**：将日常改动生产代码和切分支回退的反馈压至秒级，同时任何未知边界一律回退真实全量，绝不以局部/缓存冒充全量。
- **Reuse-First 与克制依赖**：复用原生 `go list -deps -test -json` 与仓内既有 `#99`/`#39`/`reuse.go` 骨架，不引入重型构建框架，但为未来多语言适配器与可选函数级选测预留清晰小接口。
- **渐进式披露与可审计性**：常规终端保持高信噪比单行摘要，完整选测集合、触发边、缓存命中与锚定基线通过 `dfs-cli receipt` 按需展开。
- **反腐化模块化**：所有新增逻辑按职责落入独立同级文件，绝不向 `cli.go`、`run.go`、`config.go`、`resume.go` 等热点文件堆砌新特性。

## 3. Considered Options

### 决策 1：选测粒度、依赖边界与扩展点设计
- **Option 1A（采用）**：V1 零新第三方依赖，演进原生 `go list -deps -test -json`（补齐 `*.test` `Deps`、`EmbedFiles`/`TestEmbedFiles`/`XTestEmbedFiles`、`IgnoredGoFiles`、`CgoFiles`），在**合并图（`old_verified_graph ∪ new_graph`）**上做反向依赖闭包，区分 `code`（向反向导入者传播）与 `testOnly`（`*_test.go`/`testdata/` 仅测本包），只对选中包强制实跑 `-count=1`。同时在 `internal/testplan` 定义消费方小接口 `ImpactAdapter` 与结构化单元 `SelectedUnit{ID, Argv, SubTests, Reason, Cacheable}`，为未来多语言原生适配器（Vitest `--changed`、Jest `--findRelatedTests`）及可选函数级选测（Option 1B）预留接缝。
  - **Pros**：零依赖膨胀（调研证实 `goaffected`/`go-testsplitter` 核心均在 `internal/` 无法导入）；直接复用 `#99` 与 Go 原生包元数据；未来扩语言或函数级选测无需重构 `run`/`receipt`/`storage`。
  - **Cons**：V1 对单个超大测试包内修改单个函数仍重跑整个包；多语言原生适配器留待 V2 按需接入。
- **Option 1B（弃用于 V1，预留接缝）**：立即引入 `golang.org/x/tools/go/packages` 做顶层声明/函数级细粒度选测（类似 `go-testsplitter`）。
  - **Pros**：单个大包内可只跑受影响的 `TestXxx`。
  - **Cons**：引入 `x/tools` 与全量类型检查成本高；遇 `init()`、包变量、接口/反射仍须回退整包；增加 `-run` 过滤与 `#104` 零用例边界复杂度。未来若经独立 ADR 例外启用，必须遵守**部分函数通过绝不写入整包级缓存**的硬约束。
- **Option 1C（弃用）**：去掉 `-count=1`，直接信任或经 `GOCACHEPROG` 封装 Go 原生 `GOCACHE` 免测受影响包。
  - **Pros**：复用度最高。
  - **Cons**：原生缓存不追踪跨进程子进程文件读取（如 `tests/e2e` 启动 `git`/`dfs-cli`）与 cgo C 库变化，且难以独立承载 DFS `#104` 正向实证与 Stop 溯源审计。

### 决策 2：诚实分层回执、锚定 `all` 基线与渐进式披露
- **Option 2A（采用）**：回执绝不冒充 `all`——签发显式范围（如 `impact:<ran>/<total>`），在 `dfs-state.json` 向后兼容地扩展溯源字段：`source`（`executed | reused | mixed`）、`baseline_tree`（锚定的最近一次真实 `all` 树哈希）及紧凑统计摘要。每次选测始终以 **`baseline_tree -> 当前 worktree`** 计算完整受影响集（禁止无限 `impact -> impact` 链式漂移），对同基线下已实跑通过且输入未再变的包由基线内单位缓存承接；若受影响包比例超过 `max_affected_ratio`（默认 `0.6`）或命中共享路径/基线缺失，自动回退真实全量并刷新 `baseline_tree`。终端默认输出一行高信噪比摘要，完整明细按需通过 `dfs-cli receipt` 渐进式披露。门禁分层：本地 Stop 接受 `all` / `scoped:*` / `impact:*`；`CI`、`--fresh`、`--acceptance` 始终强制真实全量。
  - **Pros**：既让小改生产代码秒级可信过 Stop，又防止增量偏差跨多轮提交无限累积；`dfs-cli receipt` 完全透明。
  - **Cons**：`dfs-state.json` 新增可选溯源字段，需同步扩展 `internal/receipt` 与 `dfs-cli receipt` 渲染并保持对旧 v5.0.x 回执文件的零破坏读取。
- **Option 2B（弃用）**：允许 `impact -> impact` 无限链式接力（每次只 diff 上一张回执树）。
  - **Pros**：连续修改不同模块时速度最快。
  - **Cons**：一旦某次选测漏配跨进程隐式边，误差将跨所有后续提交静默滚雪球，失去距上次全量的硬锚点。
- **Option 2C（弃用）**：选测/增量缓存仅作为开发期反馈，不签发 Stop 回执。
  - **Pros**：保守简单。
  - **Cons**：与现有 `dfs-cli run ./internal/<pkg>` 价值重叠，无法解除“改完小代码过 Stop 仍被迫等全量”的核心阻塞。

### 决策 3：`.dfs.toml` 配置形态与 `[tests.scopes]` 共存规则
- **Option 3A（采用）**：新增独立的 opt-in 配置表 `[tests.impact]` 与 `[tests.cache]`（默认关闭，存量仓库零行为变化），与 `[tests.scopes]` 形成清晰的**三级正交级联**：
  1. 改动完全命中 `[tests.scopes]`（纯文档 / 仅 `*_test.go`）→ 走现有 `#39` 静态窄跑（0ms 探测）；
  2. 否则若 `[tests.impact].enabled = true` 且存在可信 `baseline_tree` → 走图影响选测 + 基线内增量缓存；
  3. 任意共享路径（直接复用 `testplan.DefaultSharedPaths` + `scopes.shared_paths` 单一规则源）、删除/重命名/未归属文件、build tag 无法归属、图错误、超 `max_affected_ratio`、跨基线或不支持语言 → 立即 fail-closed 回退全量 `all`。
  - `[tests.impact]` 显式支持：`enabled`（默认 `false`）、`max_affected_ratio`（`(0, 1]`，默认 `0.6`）、`always_run`（始终实跑且 `cacheable = false` 的包模式列表）、`[[tests.impact.triggers]]`（`name`、`paths`、`packages` 或 `all = true`、`cacheable` 默认 `false`）。
  - `[tests.cache]` 显式支持：`env_keys`（可选显式白名单，默认不设）、`max_full_entries`（有界同树全量缓存条目上限，默认 `8`，硬上限 `32`）。
  - **Pros**：静态路径命令路由与动态图选测职责正交；共用 `shared_paths` 单一规则源；老版本 `.dfs.toml` 零破坏。
  - **Cons**：增加两个可选顶层子表与对应白名单校验逻辑（集中在独立文件 `internal/config/impact_config.go`）。
- **Option 3B（弃用）**：将图选测、阈值与 `triggers` 塞入现有 `[tests.scopes]` 表中扩展。
  - **Pros**：少一个 TOML 子表。
  - **Cons**：混淆“静态路径→任意命令”与“原生依赖图→包集合”两种模型，增加既有 schema 校验复杂度与理解负担。

### 决策 4：可信增量缓存的环境变量指纹、前置红线与失效契约
- **Option 4A（采用）**：**混合严格策略 + `#103`/`#104` 硬失效 + Azure TIA 失败必重跑 + `<git-dir>/` 有界存储**：
  - **默认 fail-closed 环境指纹**：缓存键由 `GOOS/GOARCH`、Go 与 `compile` 二进制文件身份、`go.mod`/`go.sum`/local replace 清单、有效 argv，以及**仅剔除极小审定终端/UI 噪声表**（`PWD`, `OLDPWD`, `SHLVL`, `TERM`, `TERM_PROGRAM`, `TERM_PROGRAM_VERSION`, `WT_SESSION`, `WT_PROFILE_ID`, `COLORTERM`, `LINES`, `COLUMNS`, `PS1`, `_`）后的**全部其余环境变量**组成。任何未声明测试开关（如 `#103` 复现开关）、`DFS_*`、`GO*`、`CGO*`、`CI` 变动均立即失配。
  - **可选 Nx 风格显式白名单**：仅当仓库在 `[tests.cache]` 显式声明 `env_keys = [...]` 时，才按白名单计算环境指纹，且强制保留不可排除的工具链与 CI 键集合（`GO*`, `CGO*`, `CC`, `CXX`, `CI`, `GITHUB_ACTIONS`, `TF_BUILD`, `BUILD_BUILDID`）。
  - **失效与失败记忆**：遵守 `#103`（同树/单元失败、超时、取消立即作废对应缓存）与 `#104`（零用例永不写入缓存、永不签发回执）；记录 `last_failed_units`，确保上次失败的包在下一次选测时**无条件必跑**且不可命中缓存。
  - **有界持久化**：所有缓存与基线快照严格保存在 `<git-dir>/`（`dfs-impact-baseline.json` 与 `dfs-unit-cache.json`），经 `internal/fsio` 原子替换；单文件硬上限 `2 MiB`，同树全量缓存有界 LRU（默认 8 条）；遇文件损坏、超限、schema 不匹配或校验失败一律静默丢弃并 fail-closed 回退全量。
  - **Pros**：根治 `#103` 式环境变量假绿，同时消除跨终端会话噪声导致的无效失配；失败必重跑与有界容量兼顾可靠性和磁盘安全。
  - **Cons**：若用户在审定噪声表之外存在高频变动的无害壳变量，默认模式下可能仍需通过 `[tests.cache] env_keys` 显式收窄。
- **Option 4B（弃用）**：效仿 Nx 默认仅哈希 `GO*` + 用户手动配置的 `env_keys`，忽略其余全部环境变量。
  - **Pros**：默认命中率最高。
  - **Cons**：任何读取未声明环境变量的测试（正是 `#103` 的复现路径）都会命中旧缓存造成假绿，违背 fail-closed 原则。
- **Option 4C（弃用）**：保留 `reuse.go` 对完整 `os.Environ()` 零过滤哈希。
  - **Pros**：实现零改动。
  - **Cons**：新开终端或切换 Agent 会话几乎必然失配，使多条目同树全量缓存收益大打折扣。

## 4. Decision Outcome

采用 **Option 1A + Option 2A + Option 3A + Option 4A**（于 2026-12-24 经两轮 Frontier Grill 由维护者确认）：
- **硬前置门禁**：`#103`（失败使同树旧回执失效）与 `#104`（Go/Node 零用例阻断）必须先于或作为不可分割前置满足后，才允许开启执行侧选测与包级增量缓存；
- **架构落位（严守 500 行红线与四层 DAG）**：
  - `internal/config/impact_config.go`：`[tests.impact]` 与 `[tests.cache]` 解码与严格白名单校验；
  - `internal/testplan/impact.go` + `internal/testplan/impact_select.go`：`ImpactAdapter` 接口、`SelectedUnit` 模型、`old_graph ∪ new_graph` 合并闭包、`code/testOnly` 区分、`triggers` 与 `always_run` 解析；
  - `internal/reuse/env_fingerprint.go` + `internal/reuse/cache.go`：单一环境/工具链指纹规范化与缓存命中/失效纯判定；
  - `internal/storage/impact_baseline.go` + `internal/storage/unit_cache.go`：`<git-dir>/` 有界原子读写（≤ 2 MiB）；
  - `internal/run/impact_run.go`：选测执行、缓存复用、失败记忆与基线刷新编排（`internal/run/run.go` 仅加薄调用钩子）；
  - `internal/receipt/receipt.go` + `internal/receipt/view.go`：向后兼容的溯源字段（`source`、`baseline_tree`、`impact_summary`）与渐进式披露渲染。

## 5. Consequences and Trade-offs

- **Positive**：
  - 日常修改 Go 生产代码从全量回归压至受影响包 + 显式 E2E 触发边，兼顾秒级反馈与可信 Stop 回执；
  - 切回已验证树/分支可通过多条目同树全量缓存秒级复用，且不再被终端会话噪声反复击穿；
  - 预留 `ImpactAdapter` 与 `SelectedUnit.SubTests` 接缝，未来扩充 Vitest/Jest 或函数级选测无须推倒重来；
  - 通过 `dfs-cli receipt` 渐进式披露完整证据，保持常规输出简洁、审计链条完整。
- **Negative & Mitigations**：
  - 仓库若包含跨进程 E2E 或读取包外资源的测试，需在 `[tests.impact.triggers]` 或 `always_run` 中显式声明（**缓解**：默认关闭，启用前由 `dfs-cli inspect --impact` 预览提示，且 CI 始终独立跑全量兜底）；
  - `<git-dir>/` 新增两个受控状态文件（**缓解**：严格单文件 ≤ 2 MiB、有界 LRU、永不写入工作区、损坏即安全丢弃回退全量）；
  - `dfs-state.json` 增加可选溯源字段（**缓解**：严格保持 `schema_version = "1"` 向后兼容，缺省字段按 `unknown` 处理，不破坏旧回执读取与 `v4.5.0`/`v5.0.x` 兼容边界）。
- **Compliance Guardrails**：
  - `go test -count=1 ./tests/architecture`：守住四层单向依赖与用例隔离；
  - 纯单测反例矩阵（`internal/testplan/impact_select_test.go`、`internal/reuse/cache_test.go`）：覆盖删除/重命名/新增文件、移除旧 import（验证 `old_graph ∪ new_graph`）、`EmbedFiles`/`TestEmbedFiles`/`XTestEmbedFiles`、`testdata/`、`code vs testOnly`、`triggers` `cacheable=false`、`max_affected_ratio` 回退、`last_failed_units` 必重跑、审定噪声表 vs 非噪声环境开关（`#103` 反例）、`#104` 零用例禁缓存、`CI`/`--fresh`/`--acceptance` 强制绕过；
  - 影子对照验收：在 `defensive-cli` 本仓启用前须做实测对照（真实改动下对比选测耗时、命中包集合与全量结果一致性，不得用未测假设替代实测数据）。

## 6. Four Known Defect Classes Pre-Check

1. **Error-classification width**：
   - `.dfs.toml` 中 `[tests.impact]`/`[tests.cache]` 配置非法或出现未知键 → **永久配置错误，阻断退出 `1`**；
   - 基线缺失/损坏、`go list` 超时或报错、存在未归属/删除/重命名/build-tag 不可归属文件、命中共享路径、受影响比例超限 → **安全降级回退全量 `all`**，并在 stdout 打印一行 `[NOTE]` 根因（绝不静默降级、绝不放行空跑）；
   - 选中包测试失败、`#104` 零用例、运行中工作树变更 → **阻断退出 `1`**，立即作废相关缓存并记录 `last_failed_units`。
2. **Cancelled-context teardown**：
   - 在 `go list` 探测或选中包执行阶段收到取消/超时信号时，立即停止后续任务派发，经 `internal/process` 独立的非取消 `cleanupCtx`（`context.WithTimeout(context.Background(), 2*time.Second)`）回收全部子进程树；随后使用同步有界本地原子写完成缓存失效与 `last_failed_units` 落盘（不依赖已取消的 `ctx`），且**绝不签发回执或写入通过缓存**。
3. **Progress semantics**：
   - 终端摘要、回执与 `dfs-cli receipt` 均报告**绝对覆盖状态**（`all` vs `impact:<ran>/<total>`、`reused=<k>`、`source: executed|reused|mixed`、锚定 `baseline_tree`），绝不用单次增量计数冒充全量覆盖；恢复或复用命中时仍清晰区分“实跑单元”与“基线复用单元”。
4. **One rule, two implementations**：
   - 共享路径回退规则唯一归属 `testplan.DefaultSharedPaths` + `scopes.shared_paths`，禁止在 `[tests.impact]` 再维护一份副本；
   - 路径 glob 匹配唯一复用 `gate.GlobToRegex`；
   - Go 依赖图探测与闭包计算由 `internal/testplan/impact*.go` 与 `internal/run/impact*.go` 单一实现同时服务 `inspect --impact` 与 `run`，避免影子计划与真实执行漂移；
   - 工具链与环境变量指纹由 `internal/reuse/env_fingerprint.go` 单一构造，同时服务 `reuse_full` 与增量单元缓存。

## 7. Out of Scope / Fog of War（隔离至后续演进）

以下能力明确不纳入 V1 实施范围（零 `TODO`/`TBD` 残留）：
- Vitest / Jest / pytest 原生选测适配器（V2 按需基于 `ImpactAdapter` 扩展）；
- Go 函数级细粒度选测（V2 若确有单大包长尾痛点，另立 ADR 例外准入 `golang.org/x/tools/go/packages` 并沿用 `SelectedUnit.SubTests` 接缝与“禁写整包缓存”护栏）；
- 跨机器远程缓存服务端（Bazel Remote / S3 / HTTP CAS）与自定义 DAG 并发调度器；
- 高级 glob 语法扩展（仅当现有 `gate.GlobToRegex` 确无法满足真实配置需求时，另立 ADR 例外评估 `bmatcuk/doublestar/v4`）。
