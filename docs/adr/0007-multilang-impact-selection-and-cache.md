---
title: "ADR-0007: 多语言影响选测、结构化正向证据与适配器分级缓存契约"
date: 2026-12-25
status: accepted
decision-makers: defensive-cli maintainers
---

# ADR-0007：多语言影响选测、结构化正向证据与适配器分级缓存契约

> **前置实证**：上游 CLI 源码、Go 生态库核查与仓内接缝审计见 [Research Brief (2026-12-25)](../specs/2026-12-25-multilang-impact-selection-research.md)。
> **架构约束**：遵循 [docs/ARCHITECTURE.md](../ARCHITECTURE.md) 四层单向依赖、单文件 500 行防膨胀红线与 Reuse-First 复用阶梯；继承 [ADR-0006](0006-impact-selection-and-trusted-cache.md) 的诚实分层回执、`#103`/`#104` 失效红线与 `ImpactAdapter` 接缝。

## 1. Context and Problem Statement

`ADR-0006`（`#110`/`#111`）已为 Go 仓库落地了基于 `go list -deps -test -json` 的 fail-closed 影响选测与可信增量缓存，并预留了 `ImpactAdapter` 接缝。但在跨语言项目（Issue `#33` / `#93`）中仍存在三项核心缺口：

1. **Node 与 Python 仓库无法受益于智能选测**：当前 `internal/run/impact_run.go` 与 `internal/run/run.go` 仅对 `go.mod` 仓库启用 `[tests.impact]` 与 `[tests.cache]`；Vitest、Jest 与 pytest 项目修改生产代码仍被迫全量回归。
2. **黑盒适配器缺少防假绿缓存边界**：Vitest（`vitest/node` `createVitest` → `getRelevantTestSpecifications`）与 Jest（`--listTests --json --findRelatedTests`）仅输出受影响测试文件列表，不导出每个测试文件的完整传递依赖闭包；若照搬 Go 的单单元 `UnitProof` 缓存，两次中间修改之间的隐式传递依赖变化将无法被感知。
3. **运行时边界需提前定死**：需明确 DFS 是继续保持“轻量渐进门禁 + 复用原生测试 runner”，还是升级为自研测试运行时 / 常驻 daemon。

## 2. Decision Drivers

- **Reuse-First 与零新增 Go 依赖**：优先复用原生 Vitest/Jest CLI 能力以及仓内已批准的 `grove` Python AST 解析器（ADR-0004），不引入新第三方依赖。
- **Fail-Closed 与诚实分层证据**：严格守住 `#103`（失败必失效与必重跑）与 `#104`（正向非零测试证据），绝不对黑盒适配器做盲盒单文件缓存。
- **分期可控交付**：统一多语言契约，先用具备官方原生列表与 JSON 报告能力的 Node 生态验证多语言抽象，再接入 Python 静态图。
- **反腐化模块化**：所有新增逻辑按职责落入独立同级文件，严守 500 行线与四层 DAG。
- **不演进为重型运行时**：保持单二进制、零常驻 daemon、不把目标项目运行时变成 CLI 依赖。

## 3. Considered Options

### 决策 1：语言范围与落地节奏
- **Option 1A（采用）**：在同一份 `ADR-0007` 中统一多语言接口、配置、基线、证据与缓存契约，**分两期实施**：Phase 1 实现 **`Vitest` + `Jest`** 原生适配器；Phase 2 实现 **Python `pytest`** 适配器。
  - **Pros**：Vitest/Jest 拥有官方原生反向依赖列表与同构 JSON 报告，最适合先跑稳多语言 `ImpactAdapter`、基线 schema 与证据解析；两期 PR 边界清晰、验证风险可控。
  - **Cons**：Python 仓需等待 Phase 2 交付。
- **Option 1B（弃用）**：Phase 1 优先做 Python `pytest`，Node 放 Phase 2。
  - **Pros**：先服务纯 Python 仓库。
  - **Cons**：需同步处理 `src/` 布局、`conftest.py` 传播、动态导入扫描等多项静态图边界，同时承担首次多语言框架扩展风险。
- **Option 1C（弃用）**：单一波次同时实施 `Vitest` + `Jest` + `pytest`。
  - **Pros**：一次交付全部目标语言。
  - **Cons**：单次变更面和三套真实运行时的跨平台 E2E 验证成本过高，违背小步可审计原则。

### 决策 2：Python `pytest` 选测机制与“运行时”演进边界
- **Option 2A（采用）**：Phase 2 零新 Go 依赖，**复用 `go.mod` 已批准的纯 Go AST 解析器 `grove` 与 `internal/audit/structure/graph.go` 的 `ResolveImports`** 构建 `old_graph ∪ new_graph`，并配置保守 fail-closed 护栏（识别 `src/` 根布局；祖先 `conftest.py` 变更传播到子树、根 `conftest.py` 回退全量；AST 检出 `importlib`/`__import__`/`pytest_plugins` 回退全量；删除/重命名/共享配置回退全量；非 `.py` 资产走 `triggers`）。同时明确**不升级为重型自研测试运行时 / 常驻 daemon / OS 沙箱**；未来若实测静态图在真实 Python 仓回退全量比例过高，仅按需立项 **V3 轻量级临时只读边采集器**（如基于 `sys.monitoring` 导出 `test_file -> .py` 映射后退出，不替代原生 `pytest`）。
  - **Pros**：零新 Go 依赖、零目标仓插件要求、天然锚定 `baseline_tree`、完全保留 DFS 轻量定位。
  - **Cons**：静态图对动态导入与跨文件非导入 fixture 偏保守，部分改动会回退全量。
- **Option 2B（弃用）**：委托外部插件 `pytest-testmon`。
  - **Pros**：能追踪动态覆盖率依赖。
  - **Cons**：强制目标仓预装插件；与 `--cov`/debugger 冲突（自动停止采集）；逐次增量 `.testmondata` 破坏 `baseline_tree` 锚定；仍盲视静态资产与网络服务。
- **Option 2C（弃用）**：Python 不做自动影响选测，仅保留 `[tests.scopes]` 静态规则。
  - **Pros**：零开发成本。
  - **Cons**：无法解决 Python 仓库修改生产代码被迫全量的核心痛点。
- **Option 2D（弃用）**：将 DFS 升级为自研测试运行时、常驻 daemon 或 OS/syscall 沙箱追踪（类 Bazel/Buck2）。
  - **Pros**：理论上可捕获任意动态导入与外部文件读取。
  - **Cons**：违背 `AGENTS.md` 单二进制轻量渐进门禁定位；需长期背负跨 Python/Node/OS/C 扩展的兼容成本与高维护复杂度。

### 决策 3：配置兼容性、结构化正向证据与适配器分级缓存
- **Option 3A（采用）**：
  1. **配置向后兼容扩展**：`[tests.impact]` 新增可选 `adapter = "auto" | "go" | "vitest" | "jest" | "pytest"`（默认 `"auto"`，仅唯一明确识别时启用，混仓或歧义直接回退全量）；`triggers`/`always_run` 新增语义中性的 `targets`，完全兼容保留 Go V1 的 `packages`（同一规则同时写 `packages` 与 `targets` 报配置错误）。
  2. **原生列表避开 fail-open 与不存在的 CLI flag 陷阱**：上游 `vitest-dev/vitest` `packages/vitest/src/node/cli/cli-config.ts` 中 `related: null`（`--related` 不是 `vitest list` 的 CLI flag）。因此 Vitest 改为解析 `node_modules/vitest/package.json` 的 `"exports"["./node"]` 并由本地 `node --input-type=module` 调用 `createVitest('test', { related: changedFiles, watch: false, run: true })` → `getRelevantTestSpecifications()`（面向 Vitest `>= 3.0`，旧版安全回退全量；脚本将 `opts.related` 转为相对仓库根的绝对路径并补齐 `TEST`/`VITEST`/`NODE_ENV` 默认值以对齐真实 CLI `prepareVitest` 与自定义 `root` 行为），将列表写入 `<git-dir>/dfs-vitest-list-*.json` 临时文件后立即删除（**禁用 `--changed`**）；Jest 使用 `jest --listTests --json --findRelatedTests <changedFiles...>`（**禁用 `--onlyChanged`/`--changedSince`**）。均由 DFS 用 `baseline_tree -> worktree` 计算变更集并显式传参，空列表 `[]` 一律回退全量。
  3. **统一 `#104` 结构化 JSON 证据**：Vitest（`--reporter=default --reporter=json --outputFile=<git-dir-tmp>`）与 Jest（`--runTestsByPath <selected...> --json --outputFile=<git-dir-tmp>`）共用一份纯 Go JSON 报告解析器，要求 `success == true` 且总通过数与每个选中文件 `numPassingTests > 0`。
  4. **按适配器能力诚实分级缓存（对齐 `#115`/`#116`）**：环境指纹对齐 `#115` 对 `ADR-0006` 的保守修订——**默认哈希 100% 环境变量，零隐式终端噪声过滤**；仅当仓库显式配置 `[tests.cache].env_keys` 时按白名单收窄，并强制保留 Go/Node/locale/CI 关键键。全语言共用**多条目整树全量 LRU 缓存**（`FullEntries`，绑定整树哈希 + 运行时/lockfile/环境指纹，且须满足 `#116` `len(LastFailedUnits) == 0 && len(AlwaysRun) == 0`）与**锚定 `baseline_tree` 影响选测**；但**单单元 `UnitProof` 缓存仅向拥有完整传递文件闭包的适配器开放**（Go、Phase 2 Grove Python），Vitest/Jest 黑盒适配器对选中文件一律实跑（`Cacheable: false`），绝不做盲盒单文件缓存。
  - **Pros**：兼容 V1 配置与回执；彻底避开 `--changed`/`--onlyChanged` 空跑假绿和黑盒单文件假绿；证据解析与 Node 识别各有单一规则源。
  - **Cons**：Vitest/Jest 无法在 `baseline_tree` 内跨多轮复跑跳过“之前已实跑且本次仍被选中”的单测试文件。
- **Option 3B（弃用）**：强行对 Vitest/Jest 启用单文件 `UnitProof` 缓存或自研 JS/TS 模块图解析器。
  - **Pros**：理论上可进一步减少重跑文件数。
  - **Cons**：缺乏完整传递闭包时存在静默假绿风险；自研 JS/TS 模块解析（tsconfig paths、exports、alias、plugin transforms）维护成本极高。

## 4. Decision Outcome

采用 **Option 1A + Option 2A + Option 3A**（于 2026-12-25 经两轮 Frontier Grill 由维护者确认）。

Phase 1（`Vitest` + `Jest`）模块落位（严守 `docs/ARCHITECTURE.md` 四层 DAG 与单文件 500 行线）：
- `internal/config/impact_config.go` + `internal/config/node_detect.go`：`adapter`/`targets` 校验与单一规则源 Node 运行器识别（同步服务 `inspect.go` 与 `run`）；
- `internal/storage/impact_baseline.go`：向后兼容扩展 `Adapter`、`TotalTestable`、`TestFiles`（V1 Go 空 `Adapter` 仍有效，未知 `Adapter` 拒绝）；
- `internal/engine/node_json_evidence.go`：Vitest/Jest 同构 JSON 报告纯解析器与命令安全资格检查（拒收 `--passWithNoTests`/`--watch`/`--shard`/`-t`/`--changed`/`--onlyChanged`/`--changedSince`）；
- `internal/testplan/impact_node.go`：`NodeSharedPaths` 与纯函数 `SelectNodeImpact`（强制 `Cacheable: false`）；
- `internal/reuse/env_fingerprint.go` + `internal/reuse/node_fingerprint.go`：扩展 `MandatoryEnvKey`（`NODE_ENV`/`NODE_OPTIONS`/`NODE_PATH`/`VITEST`/`JEST_WORKER_ID`/`TZ`/`LC_ALL`/`LANG`）并构建 Node 工具链指纹；
- `internal/run/impact_node.go`：本地 runner 解析（禁用 `npx` 联网下载）、列表探测、临时报告文件清理、整树全量 LRU 与锚定影响选测编排；`internal/run/run.go` 与 `internal/run/impact_run.go` 仅加薄分发钩子。

## 5. Consequences and Trade-offs

- **Positive**：
  - 将 `ADR-0006` 的 fail-closed 选测与有界缓存契约平滑推广到 Node 与 Python，无需新增任何 Go 依赖；
  - 彻底隔绝 `--changed`/`--onlyChanged` 空命中假绿与黑盒单文件缓存假绿；
  - 统一 Node 运行器识别与 JSON 证据解析，避免 `inspect` 与 `run` 规则漂移；
  - 清晰划定“边观测可演进、重型运行时不做”的边界，保护单二进制轻量属性。
- **Negative & Mitigations**：
  - Vitest/Jest 黑盒适配器对选中文件始终实跑，不启用单文件 `UnitProof` 复用（**缓解**：多条目整树 LRU 缓存 `FullEntries` 仍覆盖切分支与未变树回退场景）；
  - 临时 JSON 报告写入 `<git-dir>/`（**缓解**：固定前缀命名并在 `defer` 与取消/超时路径上强制删除，永不写入工作区）；
  - Windows `.cmd` shim 存在参数长度与引号风险（**缓解**：优先解析 `node_modules/<pkg>/package.json` `bin` 入口直调 `node <cli.js>`，并设命令行长度阈值超限自动回退全量）。
- **Compliance Guardrails**：
  - `go test -count=1 ./tests/architecture`：守住四层单向依赖与包分类；
  - 纯单测反例矩阵：`internal/config`、`internal/storage`、`internal/engine`、`internal/testplan`、`internal/reuse` 覆盖非法 `adapter`、同时指定 `packages`/`targets`、Vitest/Jest JSON 零通过与缺文件（`#104`）、安全 flag 拒绝、空列表 `[]`/删除/重命名/共享路径回退、`Cacheable == false` 断言、`NODE_ENV` 不可被 `env_keys = []` 排除（`#103`）；
  - 跨平台子进程 E2E：`tests/e2e/impact_node_contract_test.go` 用确定性本地 stub 验证完整生命周期与 `#103`/`#104` 回归，同时保证 Go V1 E2E 零回归。

## 6. Four Known Defect Classes Pre-Check

1. **Error-classification width**：
   - `.dfs.toml` 中未知键、非法 `adapter`、同一触发器同时配置 `packages` 与 `targets` → **永久配置错误，阻断退出 `1`**；
   - 探测命令超时/报错、未识别混仓、删除/重命名、共享配置或 lockfile 变更、选中列表为空 `[]`、命令行超长度阈值、超 `max_affected_ratio` → **安全降级回退全量 `all`**，并在 stdout 打印单行 `[NOTE]` 根因；
   - 选中测试失败、JSON 报告缺失/损坏或 `#104` 零通过 → **阻断退出 `1`**，立即执行 `#103` 缓存失效并记录 `last_failed_units`。
2. **Cancelled-context teardown**：
   - 在列表探测（`vitest/node` `createVitest`/`jest --listTests`）或测试执行阶段收到取消/超时信号时，经 `internal/process` 独立非取消上下文回收子进程树，清理 `<git-dir>/` 临时 JSON 报告与列表文件，并在同步非取消路径完成 `#103` 缓存失效与 `last_failed_units` 落盘，绝不签发回执。
3. **Progress semantics**：
   - 沿用 `ADR-0006` 绝对覆盖语义（`impact:<ran>/<total>`、`source: executed|reused|mixed`、锚定 `baseline_tree`）；对无单文件缓存的 Vitest/Jest，`reused` 仅在整树全量 LRU 命中时出现，影响选测实跑一律标 `executed`。
4. **One rule, two implementations**：
   - 共享路径统一由 `testplan.DefaultSharedPaths` + 按语言静态共享清单（`testplan.NodeSharedPaths`）+ `cfg.Scopes.SharedPaths` 组合，单一规则源服务所有适配器；
   - Vitest/Jest 静态识别由 `internal/config/node_detect.go` 单一实现同时服务 `inspect` 与 `run`；
   - Vitest 与 Jest 报告解析由 `internal/engine/node_json_evidence.go` 单一纯函数实现。

## 7. Out of Scope / Evolution Seam

以下能力明确不纳入 `ADR-0007` Phase 1/2 实施范围：
- V3 轻量级 Python 动态边采集器（如基于 Python 3.12+ `sys.monitoring`）：仅在 Phase 2 `grove` 静态图于真实 Python 仓出现高回退率实测证据后，另立 ADR 评估；
- 重型自研测试运行时、常驻 DFS daemon 或 OS/syscall 沙箱追踪；
- Node monorepo `workspaces` 自动影响选测；
- 跨机器远程缓存服务端。
