---
title: "ADR-0001: 以 v4.5.0 为对照，按行为迁移到 Go"
date: 2026-12-21
status: accepted
decision-makers: defensive-cli maintainers
---

# ADR-0001：以 v4.5.0 为对照，按行为迁移到 Go

## 1. 背景

[Issue #38](https://github.com/ROM4n2/defensive-cli/issues/38) 已选 Go。基线为
[v4.5.0](https://github.com/ROM4n2/defensive-cli/releases/tag/v4.5.0)
（f319e4139090e3e25988765859e5467e462b3730）。目标是换可执行文件，不换工作流。
Python 冻结为对照和回退版本，切换前仍是唯一默认入口。#33 保持独立。

## 2. 决策依据

以下为基线源码（A，一手；行号固定在上述提交）：

- `src/dfs_cli/config.py:147-151`：根 go.mod 优先于 pyproject.toml。过早放在根目录会改变本仓自测。
- `src/dfs_cli/common/gitops.py:266-291`：使用临时索引执行 Git add -A 和 write-tree。
  不用 HEAD、真实暂存区或自写目录摘要代替；比对真实索引前后内容。
- `src/dfs_cli/check.py:137-193`：干净树直接放行并重置计数。脏树先查保护路径、预算、
  skip，再比树。普通 Stop 不另绑分支或命令；独立验收才绑定树与有效 argv（state.py:40-43）。
- `src/dfs_cli/runner.py:238-250,850-867`：普通定向不签发，但根 Go ./...、快测及自动选测
  不能一概按普通定向处理。测试中树变化不签发。未签发新回执不等于旧回执已清空。
- `src/dfs_cli/state.py:46-106`：每个 worktree 使用自己的 Git 目录，格式版本为字符串 1；
  原子替换不保证并发读改写不丢更新。不能让两个实现同时向同一份状态写入做对照。

## 3. 备选

1. 一次重写再对比：不需要过渡目录，但失败时很难区分 Git、进程和策略差异，拒绝。
2. 让 Python 默认入口逐步转调 Go：可复用旧路由，但用户提前承担双运行时和版本错配，拒绝。
3. 同仓独立候选入口，按可观察行为分批替换：多维护一段时间的对照测试，但每步都可停在旧版。推荐。

## 4. 推荐方案与验收顺序

过渡期采用 `go/cmd/dfs-cli` 和 `go/internal`。命令层只解析与输出，Git 快照、回执、
进程执行各有单一边界；run 和 check 共用同一套配置和状态逻辑。候选程序以绝对路径从仓外调用，
不覆盖 PATH，不把产物写进被测树。根目录跑 `dfs-cli run`，另跑 `go -C go test ./...`；
任一结果不能代表另一套。下面均为未来验收条件，不是已通过的测试。

| 阶段 | 交付边界 | 放行条件 |
| --- | --- | --- |
| PR 1 | 先录 Python 基线，再做最小 run 与 Stop | 下述双向矩阵通过；不迁其他命令 |
| PR 2 | 进程层 | cwd、argv、不读交互 stdin、双流、超时原因对齐；子孙持有输出管道仍限时退出，Unix 进程组和 Windows Job Object 实测无残留 |
| PR 3 | 测试入口和范围 | 显式优先、扁平 pytest、嵌套 Go、Node、只读 discover；定向、快测、全量和独立验收分别对照 |
| PR 4 | 长任务与复用 | 分片续跑、软超时、中断恢复、默认关闭的本地 Go 全量复用、--fresh；CI 不读本地通过结果 |
| PR 5 | 补齐 check | pre-commit、CI、泄漏、地图、结构增量；旧仓逐条对比告警代码、位置、放行结果 |
| PR 6 | install 与 handoff | 临时仓实际安装、重复安装、Git/Pi hook、交接轮换与校验；沿用 PATH 调用，不复制门禁实现 |
| PR 7 | 切换演练 | Windows x64、Linux x64 无 Python 环境运行候选程序；旧配置与回执互通、实际回退 v4.5.0；另行批准后才切 tag 发布 |

### PR 1：什么才算互通

用现有 Python 测试设施驱动真实 Git 和子进程，不直接调用内部状态函数。先限定一个可识别
零用例的测试入口（建议标准 pytest 项目）；未支持的配置或命令明确阻断，列出覆盖缺口。
只做最小执行，不在这里宣称进程树回收或性能改进。

1. 从相同初态分别执行 Python→Python、Go→Python、Python→Go、Go→Go。箭头左边为 run，
   右边为 check --mode stop。每组独立建仓，组内串行；保留 argv、cwd、双流、退出码、
   Git 状态、树 ID、回执前后 JSON 和原始输出。仅归一化临时路径、时钟等波动值。
2. 在预算内制造未提交改动，先证无回执会拦，再跑测试证明放行，再改一个文件证明旧回执失效。
   单测干净树短路、保护路径、超预算、新增跳过标记、失败计数和重置。阻断必须为 1 且
   恰有两行 [BLOCK]/[NEXT]；通过为 0。旧版差异单列，不把偏差写成新规范。
3. 同仓双 worktree 用相同脏树验证隔离；覆盖暂存与未暂存混合、未跟踪、忽略文件、Unicode、
   换分支同树与异树、换命令、损坏及历史状态。失败、零用例、执行中修改、普通定向均检查
   是否新签发；分别从空状态和已有有效回执开始，核对旧凭据及独立验收字段是否保留。
4. Ubuntu、Windows PowerShell（Git 安装路径含空格）、原生 Pi Stop 均留提交号、命令、
   原始日志与检查链接。缺一项即标未验证，不以模拟 hook 或只读 JSON 代替。

### 开源复用边界

以下为一手资料（A，2026-12-21 查阅），只是候选，未引入依赖。优先标准库与系统 Git；
不引入 CLI 框架或重写 Git。现行 AGENTS.md 要求运行时仅标准库，任何例外先明确批准并记录版本、许可和构建影响。

| 用途 | 候选与限制 |
| --- | --- |
| TOML | [go-toml/v2](https://github.com/pelletier/go-toml/tree/v2.2.3) 作为解析候选，先与 tomllib 比合法及非法输入，不手写子集后静默忽略配置 |
| Windows 进程 | [x/sys/windows](https://pkg.go.dev/golang.org/x/sys/windows#AssignProcessToJobObject) 封装 Job API；实测启动到入组之间的竞争，不把杀父进程当作完成 |
| Python 结构分析 | [Go bindings](https://github.com/tree-sitter/go-tree-sitter) + [Python grammar](https://github.com/tree-sitter/tree-sitter-python) 仅做独立可行性验证；语法树不等同 CPython ast |

PR 1 后可提前验证解析器，不混入首个 PR。用导入图、复杂度、占位函数、空测试、语法错误、
多字节列位置和重复结构样例比较；验证两平台构建和动态库依赖。对不齐则保留 Python 正式版，不删检查。

## 5. 代价与护栏

- 并行期需维护对照样例；按固定基线生成，不能让两个实现各自生成自己的期望值。
- 配置错误不自动重试；Git、启动、超时和写入失败保留具体原因，不自动重跑用户命令。
  取消后独立限时清理，不能写成功；续跑展示绝对完成量，不累加重复分片。
- 迁移不顺带改变回执有效范围、并发策略或测试提速策略。兼容缺口另提决策。
  无 Python 指 CLI 本体，不意味着能在缺少 pytest 的机器运行用户的 pytest 套件。
- 发布方式若不兼容，先决定升级说明和版本。候选验证前不撤旧包、不改默认安装、不要求双装。

## Amendment（2026-12-23，W1 工作树快照跟踪集合）

`gitops.py:266-291` 对应的 Go `WorktreeTreeHash` 原先在空临时索引上执行 `git add -A`。实测（Git
2.56.0.windows.4）证明：已提交后被加入 ignore/exclude、或已强制暂存后被加入 ignore/exclude 的路径会被空临时索引
漏掉，修改这些路径时运行前后树哈希不变，`run` 仍签发回执且 Stop 放行（Issue #68 前置 W0 复现）。

因此 Go 候选的 `WorktreeTreeHash` 改为：先用 `git ls-files --stage -z --full-name` 只读读取当前 worktree 真实
index 的跟踪条目，再经 `git update-index -z --index-info` 灌入全新临时索引（不复制原 index 的 stat 缓存与
`skip-worktree`/`assume-unchanged` 扩展标志，避免同大小改写因 stat 缓存漏检），随后在该临时索引执行 `git add -A`
与 `git write-tree`。这样复用真实 index 的跟踪路径集合（不依赖 HEAD），文件内容仍取工作树；真实 index 不被写入
或加锁，损坏 index 使 `ls-files` 非零退出时直接拒算。本段修订 §2 中“不用真实暂存区初始化临时索引”的限制；其余
快照对照条款与干净树短路规则不变。冻结 Python v4.5.0 不改动。

兼容边界：回执与进度文件格式版本不变。未含上述重叠路径的仓库树哈希与旧算法逐位相同，旧回执、续跑、验收键与
Python↔Go 顺序互通继续有效；含上述路径的受影响仓库因新旧树哈希不等使旧回执/旧进度自然失效，需用当前二进制
重跑一次 `dfs-cli run` 重签（安全方向，不误放行）。跨实现顺序读取在受影响树上同样表现为树不匹配阻断。

回归定位：Go 测试 `TestWorktreeTreeHashCommittedThenExcluded`、
`TestWorktreeTreeHashStagedIgnoredNew`、`TestWorktreeTreeHashWorktreeContentSemantics`、
`TestWorktreeTreeHashLeavesRealIndexUntouched`、`TestWorktreeTreeHashFailsClosedOnBadIndex`、
`TestWorktreeTreeHashLinkedWorktreeIsolation`、`TestRunTrackedIgnoredSnapshotReceiptAndCorruptIndex`、
`TestStopRejectsChangedIgnoredTrackedTreeAndCorruptIndex`，以及 `tests/test_go_snapshot_interop.py` 中
`test_go_tracked_ignored_mutation_blocks_run_and_stop` 与
`test_go_historical_receipt_compatibility_by_tree_domain`。
