# 架构决策

| 编号 | 状态 | 主题 |
| --- | --- | --- |
| [0001](0001-go-migration.md) | 已接受 | 以 v4.5.0 为对照，按行为迁移到 Go |
| [0002](0002-go-architecture.md) | 已接受 | Go 模块化单体、单向依赖与架构测试 |
| [0003](0003-go-dependency-waiver.md) | 已接受 | Go CLI 第三方依赖例外（go-toml/v2） |
| [0004](0004-python-parser-dependency-waiver.md) | 已接受 | Go CLI Python 解析器依赖例外（Grove + x/text） |
| [0005](0005-next-wave-scoped-testing-concurrency-and-reuse.md) | 已接受 | 收尾批次：Pre-Push 补齐、可信按需选测、有限并发与防腐模块化治理 |
| [0006](0006-impact-selection-and-trusted-cache.md) | 已接受 | 智能选测、诚实分层回执与可信增量缓存契约 |
| [0007](0007-multilang-impact-selection-and-cache.md) | 已接受 | 多语言影响选测、结构化正向证据与适配器分级缓存契约 |
| [0008](0008-default-auto-impact-and-trusted-incremental.md) | 已接受 | 默认自动准入、混合/嵌套诚实阻断与可信增量演进契约 |

架构总览：[ARCHITECTURE.md](../ARCHITECTURE.md)（四层依赖、热点拆分、扩展点与复用阶梯，改动架构或新增文件前必读）。
相关设计：[SPEC 03：长任务反馈、重复调用与异步演进](../specs/2026-12-21-run-feedback-design.md)（异步执行未立项）、[SPEC 07：迁移里程碑、切换、回退与 Python 退役](../specs/2026-12-21-go-migration-lifecycle-design.md)、[Research Brief：智能选测与可信增量缓存上游调研](../specs/2026-12-24-impact-selection-and-cache-research.md)、[Research Brief：多语言影响选测与缓存契约调研](../specs/2026-12-25-multilang-impact-selection-research.md)、[Research Brief：长跑心跳价值、高信噪比反馈与进程退出收尾](../specs/2026-12-25-run-heartbeat-and-process-exit-research.md)、[Research Brief：Node Monorepo workspaces 影响选测调研](../specs/2026-12-26-node-monorepo-workspaces-research.md)、[Research Brief：定向完整单元测试证明复用与高信噪比输出](../specs/2027-01-01-targeted-unit-proof-reuse-research.md)、[Design Spec：定向完整单元测试证明复用与高信噪比输出 (#153)](../specs/2027-01-01-targeted-unit-proof-reuse-design.md)、[Investigation Report：静态正确性检查的实际增益与低成本接入 (#152)](../specs/2027-01-01-static-correctness-investigation.md)、[Assessment Report：跨工作树 Go 不可变 CAS 与环境漂移实证评估 (ADR-0008 PR-4)](../specs/2027-01-02-cross-worktree-cas-pr4-assessment.md)。
