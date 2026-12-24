---
title: "ADR-0005: 收尾批次架构决策——Pre-Push 补齐、可信按需选测、有限并发与防腐模块化治理"
date: 2026-12-24
status: accepted
decision-makers: defensive-cli maintainers
---

# ADR-0005：收尾批次架构决策——Pre-Push 补齐、可信按需选测、有限并发与防腐模块化治理

## 1. Context and Problem Statement

`feat/go-migration`（基线 `f5ec5df`）已完成 M1–M6 主体迁移、E1 CLI/L3 契约迁移、S1/S2 Pi Stop 四态协议（#76/#78）与 W1/W2 快照与宿主任务隔离（#77/#79）。在向 Go 单线（`v5.0.0`，#38）硬切换前，仍存在四个直接阻塞日常研发与单线切换的架构与体验问题：

1. **未迁契约缺口（V0 / #38）**：`go/internal/config/config.go:80-82` 与 `go/internal/cli/cli.go:398-399` 仍将 `check --mode pre-push` 保留在 `CoverageGaps` 中并提示退回 Python `v4.5.0`。若直接退役 Python，该公开命令将成为死胡同。
2. **日常迭代耗时痛点（A / #39 / #41）**：改一个小文档或单子模块文件，裸跑 `dfs-cli run` 仍被迫执行全量测试（本仓 ~10 分钟，多模块仓 3–5 分钟），诱导开发者绕过 Stop 回执或频繁遇到 Windows 夹具竞态（#73 / `run_test.go:184` 200ms 启动竞态）。
3. **必跑检查并发边界（N/L / #43）**：`check --mode ci` 四个只读步骤目前串行执行；测试分片并发尚未在测试分层后实测原生能力，存在盲目自造通用调度器或与框架内部并发抢资源的风险。
4. **模块化防腐与重复造轮子风险**：迭代过程中 `go/internal/check/audit.go`（676 行）、`go/internal/cli/cli.go`（597 行）、`go/internal/run/run.go`（478 行）已出现职责膨胀趋势；入口文档缺少渐进式架构路由，且需明确“复用成熟开源/原生能力”与“零重型框架”的平衡准则。

## 2. Decision Drivers

- **优先解除真实开发阻塞**：将日常修改的反馈时间从分钟级压向秒级，消除 Windows 稳定性干扰，同时绝不降低测试覆盖率或以局部结果冒充全量。
- **单线切换零合同退化**：`v5.0.0` 遵循 ADR-0001“换二进制不换工作流”，不留指向已退役 `v4.5.0` 的残缺命令。
- **长期可维护性与扩展性**：防止上帝文件与隐式耦合，保留清晰的消费方小接口，通过入口路由与机械测试守住四层单向依赖。
- **不重复造轮子，不引入框架膨胀**：优先复用原生工具、标准库、仓内单一规则源，必要时按 ADR 例外准入成熟小依赖，拒绝自造脆弱解析器/调度器或引入重型框架。

## 3. Considered Options

### 决策 1：`check --mode pre-push` 缺口处置（V0）
- **Option 1A（采用）**：按 `src/dfs_cli/leak/push.py`（261 行）补齐 Go 版 `check --mode pre-push`，落位在独立文件 `internal/audit/leak/push.go`、`internal/git/push.go`、`internal/check/push.go`，清空 `CoverageGaps`。
  - **Pros**：保持 `v4.5.0` 公开命令 100% 兼容；复用现有 `internal/audit/leak/patterns.go` 单一规则集；体量小、风险可控。
  - **Cons**：增加约 300–400 行 Go 代码与跨平台（Win/Linux）非阻塞 stdin 读取测试。
- **Option 1B（弃用）**：在 `v5.0.0` 移除 `pre-push` 模式并发布破坏性说明。
  - **Pros**：零迁移工作量。
  - **Cons**：违背 ADR-0001“换二进制不换工作流”，破坏既有仓库 pre-push 防泄漏防线。

### 决策 2：#39 可信按需选测合同（A1）
- **Option 2A（采用）**：在 `.dfs.toml` 增加显式声明的 `[tests.scopes]`（默认关闭）+ 显式 opt-in 的无测试路径声明（`no_test_paths` 或 `allow_no_tests = true`，默认 `false`）。变更集取 `git diff --name-only -z --no-renames <基准树> <当前 worktree tree>`，其中基准树为上一张 `target` 为 `all` 或以 `scoped:` 开头的回执的 `tree_hash`（覆盖已提交但未测的改动，与 Stop 的 `tree_hash` 域一致），由 `internal/testplan/scope.go` 做 fail-closed 匹配：
  - 无回执、回执 `target` 为 targeted/fast/其他、基准树对象不存在或 diff 失败、任意未覆盖文件、共享根文件变更、Git 异常、`--fresh`、`--acceptance`、`CI` 环境 → **立即强制回退全量 `all`**。
  - 回退时输出一行原因（不改 0/1 退出码与 `[BLOCK]/[NEXT]` 契约）；启用 `[tests.scopes]` 的仓库回退 `v4.5.0` 前须先移除该表（`v4.5.0` 拒绝未知键）。
  - 按需通过时签发绑定完整 `tree_hash` 的回执，但 `target` 与输出明确标注真实范围（如 `scoped:frontend`、`scoped:docs-only`），绝不伪装成 `all`。
  - **Pros**：真正解决文档/前端改动触发后端全量测试的痛点；默认零行为变化；安全边界可形式化审计。
  - **Cons**：需维护声明式路径映射规则；若用户配置遗漏跨模块隐式依赖则需依赖 `shared_paths` 与 CI 全量兜底。
- **Option 2B（弃用）**：自动静态推断跨语言依赖图并默认跳过测试。
  - **Pros**：零配置。
  - **Cons**：跨语言隐式依赖（模板、配置、codegen、嵌入资产）极易漏测且复杂度极高，违背 fail-closed 原则。
- **Option 2C（弃用）**：禁止纯文档变更零命令签发，强制必须配置轻量命令。
  - **Pros**：始终有命令执行记录。
  - **Cons**：对仅改 `README.md` 且无 docs linter 的仓库强加配置摩擦，可能迫使用户写无意义 `true` 占位命令。

### 决策 3：#43 并发策略与调度器边界（N/L）
- **Option 3A（采用）**：两阶段证据驱动——先在 `internal/check/ci_runner.go` 对四个只读 CI 步骤实施 2-worker 有界并发与固定顺序确定性汇总；待 W（稳定性）和 A（测试分层/#39）完成后，仅在 `defensive-cli` 本仓实测原生并发（`go test -p`/`-parallel` 等），**原生足够即停**，仅当仍存在可测独立长尾（理论墙钟缩减 >= 20%）时才立项有界 2-worker LPT 调度器。
  - **Pros**：消除过早抽象和重复造轮子；避免叠加并发导致 Windows 文件锁与资源抖动。
  - **Cons**：若最终需要 LPT，交付延后一个测量周期（但节省了无益基础设施成本）。
- **Option 3B（弃用）**：直接设计通用 DAG 任务调度器与跨仓缓存框架。
  - **Pros**：表面通用。
  - **Cons**：违背 ADR-0002 与“先测量后优化”，大幅增加复杂度、取消清理风险与维护成本。

### 决策 4：模块化防腐、渐进披露路由与依赖复用准则
- **Option 4A（采用）**：建立 `docs/ARCHITECTURE.md` 作为权威结构地图，并在 `AGENTS.md` 顶部设置强制渐进式披露路由（L0 `AGENTS.md` → L1 `docs/ARCHITECTURE.md` → L2 ADR/SPEC → L3 包源码）；确立单文件 500 行警戒线与热点文件冻结追加规则（`check/audit.go`、`cli/cli.go`、`run/run.go`、`config/config.go` 新能力必须落独立同级文件）；确立 **Reuse-First 复用阶梯**（原生工具 → Go 标准库 → 仓内单一规则源 → 经 ADR 例外准入的成熟小开源库，严禁自造脆弱解析器或引入重型框架）。
  - **Pros**：每个新进 Agent 具备统一架构视角；从源头遏制上帝文件与规则漂移；既杜绝重复造轮子又守住精简二进制边界。
  - **Cons**：需要维护 `docs/ARCHITECTURE.md` 随新包同步更新（由 `architecture_test.go` 兜底新包未分类）。
- **Option 4B（弃用）**：仅靠口头评审与 `architecture_test.go` 导入图约束，不维护结构地图与文件拆分红线。
  - **Pros**：少一份文档。
  - **Cons**：导入图无法防止包内出现 1000 行上帝文件，也无法指导新 Agent 快速定位扩展点。

## 4. Decision Outcome

采用 **Option 1A + Option 2A + Option 3A + Option 4A**（于 2026-12-24 经维护者确认）：
- `check --mode pre-push` 补齐到 Go（PR-V0），作为 `v5.0.0` 切换前最后一项公开契约收口；
- `#39` 以显式、fail-closed、可追溯范围标签的方式落地（PR-A1），并同步推进本仓测试分层与稳定性治理（PR-W1 / EXP-W2 / PR-A2）；
- `#43` 以只读 CI 并发先行（PR-N1），测试分片先实测原生能力再按需决定 LPT；
- 所有代码实现严格遵循 `docs/ARCHITECTURE.md` 的四层边界、小接口扩展点、防上帝文件拆分规则与 Reuse-First 复用阶梯。

## 5. Consequences and Trade-offs

- **Positive**：
  - 日常小改动与文档改动不再被迫等待分钟级全量回归，同时保持完整 `tree_hash` 防篡改语义；
  - `v5.0.0` 切换后零 `CoverageGaps` 残余，用户工作流无损迁移；
  - 新能力按职责落入独立文件与消费方小接口，显著降低并行多线开发冲突与长期腐化风险。
- **Negative & Mitigations**：
  - `.dfs.toml` 增加可选 `[tests.scopes]` 配置面（**缓解**：严格白名单校验、默认关闭、未配置零影响、CI/`--fresh`/`--acceptance` 强制忽略按需跳过）；
  - 文件数量略有增加（**缓解**：同包内按修改原因拆文件，仅在有独立依赖边界时建新包，避免碎片化）；
  - `pre-push` 在 Windows/Linux 需处理非阻塞 stdin 管道（**缓解**：封装在 `internal/git` / `internal/check` 平台适配层，沿用 `push.py` 已验证行为并补跨平台单测）。
- **Compliance Guardrails**：
  - `go -C go test -count=1 ./tests/architecture`（强制四层单向依赖、用例隔离与新包分类）；
  - `internal/testplan/scope_test.go` 反例全覆盖（混合变更、未覆盖路径、共享根文件、重命名双路径、删除、无回执/非 `all`·`scoped:` 基准/基准树缺失、已提交未测改动、`--fresh`/`--acceptance`/`CI` 均必须回退全量）；
  - `internal/check` 并发同步点测试 + 串/并发逐字节输出与退出码等价测试；
  - 新增任何第三方 Go 依赖必须走独立 ADR 例外评审并同步更新 `AGENTS.md` 与 `docs/adr/README.md`。

---

## 6. Four Known Defect Classes Pre-Check

1. **Error-classification width**：
   - W 稳定性：明确区分“测试夹具冷启动超时竞态”、“WinError 5 沙箱硬策略拒绝”、“WinError 32 实时扫描瞬时锁”；不将引擎未启动或超时误报为测试失败。超时类测试不得靠放宽墙钟预算消除竞态；须在观察到前置条件（counter/pidfile/进度事件）后经 `Options.Context`/`ctx` 显式触发 deadline。
   - A 按需选测：明确区分“配置语法/schema 非法（阻断退出 1）”、“作用域命中且执行通过（`scoped:...` 签发）”、“存在未覆盖路径或 Git 状态不可确认（回退全量）”。
   - N/L 并发与 V0 `pre-push`：并发分支 panic/故障独立捕获并保留根因；`pre-push` 预算耗尽 fail-closed 阻断，不静默放行。
2. **Cancelled-context teardown**：
   - 并发 `check --mode ci` 与条件性测试分片在取消/超时时立即停止派发新任务，清理阶段复用 `internal/process` 的独立非取消 `cleanupCtx`（`context.WithTimeout(context.Background(), 2s)`）回收全部存活子进程树，绝不签发回执。
3. **Progress semantics**：
   - 所有成功与回执输出严格报告**绝对状态与真实范围**（`scoped:<name>` vs `all`、`completed/total`），跳过套件绝不冒充全量；并发结果按预设索引槽位收集，不依赖完成顺序或累加计数。
4. **One rule, two implementations**：
   - 作用域路径匹配复用 `gate.GlobToRegex`（capability → capability 同源调用），禁止手写第二套 glob 解析器；
   - `pre-push` 复用 `internal/audit/leak/patterns.go` 唯一规则表；
   - `v5.0.0` 版本号由单一源注入，切换同次删除 `src/` 消除 Python/Go 双实现。
