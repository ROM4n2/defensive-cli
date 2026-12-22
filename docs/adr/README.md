# 架构决策

| 编号 | 状态 | 主题 |
| --- | --- | --- |
| [0001](0001-go-migration.md) | 已接受 | 以 v4.5.0 为对照，按行为迁移到 Go |
| [0002](0002-go-architecture.md) | 已接受 | Go 模块化单体、单向依赖与架构测试 |
| [0003](0003-go-dependency-waiver.md) | 已接受 | Go CLI 第三方依赖例外（go-toml/v2） |
| [0004](0004-python-parser-dependency-waiver.md) | 已接受 | Go CLI Python 解析器依赖例外（Grove + x/text） |

相关设计：[SPEC 03：长任务反馈、重复调用与异步演进](../specs/2026-12-21-run-feedback-design.md)（异步执行未立项）。
