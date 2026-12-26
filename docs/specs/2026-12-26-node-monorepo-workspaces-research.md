# Research Brief: Node Monorepo `workspaces` 自动影响选测

## 1. Question & Scope
- **Question**: pnpm / npm / yarn workspaces、Vitest（`projects`）、Jest（`projects`）与 Turborepo 分别提供哪些原生依赖图与选测能力？哪些边界在 `dfs-cli` 的“零新增 Go 依赖、fail-closed、`#103`/`#104` 防假绿”约束下安全可复用，哪些会导致静默漏测（False Negative）？
- **In Scope**: 仓内 `v5.2.0` Node 适配器代码与 Vitest / Jest / pnpm / npm / Yarn / Turborepo 官方文档及源码。
- **Out of Scope**: Nx 私有图协议实现细节、跨机器远程缓存、自研 JS/TS bundler 或任务编排器。
- **Version / Date Pin**: `2026-12-26`（`dfs-cli v5.2.0` @ `d2eb752`；Vitest `>= 3.2` / `main`；Jest 30 / `main`；pnpm 11.x 文档；Turborepo 2.x 文档）。

## 2. Direct Answer
1. **现有代码真实盲区（`v5.2.0`）**：`internal/config/node_detect.go` 仅检查根 `package.json` 的 `workspaces` 字段，**未检测 `pnpm-workspace.yaml`**；且 `internal/testplan/impact_node.go` 的 `NodeSharedPaths` 仅覆盖根目录配置，未覆盖 `pnpm-workspace.yaml`、`turbo.json`、`nx.json`、`lerna.json` 与子包 `**/package.json` / `**/tsconfig*.json` / `**/vitest.config.*` / `**/jest.config.*` 等文件。若 pnpm monorepo 在根 `package.json` 配置 `"test": "vitest run"`，当前代码可能误按单仓进入 impact 选测。
2. **两类架构不能套用同一套黑盒探针**：
   - **形态 A（单根统一 Runner：Vitest `test.projects` / Jest `projects`）**：原生 `getRelevantTestSpecifications` 与 `--listTests --json --findRelatedTests` 可跨多 project 扫描，但遇到**编译型子包（`main`/`exports` 指向 `dist/`、`^build` 前置）**或 **Jest `enableSymlinks: false`（默认关闭）**时，在未构建的工作树上会出现静默漏测。
   - **形态 B（包级编排：`pnpm -r test` / `npm -ws` / `turbo run test`）**：子包各自运行独立框架且常有 `dependsOn: ["^build"]`；绕过编排器直接单测会测到旧 `dist/`（假绿），而委托编排器又缺少跨包统一的 `#104` 正向单测证据。
3. **决策结论**：仓库 `#33` 当前有 `0` 条真实 monorepo 阻塞反馈。按 YAGNI 与 fail-closed 原则，先落地 **路线 A**（补齐 `pnpm-workspace.yaml` 识别与 `NodeSharedPaths` 防穿透），不急于在零真实案例下引入复杂 monorepo 选测编排。

## 3. Claims & Evidence
| # | Claim | Tier | Locator | Version / Date |
|---|---|---|---|---|
| 1 | `DetectNodeRunner` 仅检查 `package.json.workspaces`，未检查 `pnpm-workspace.yaml`；存在 `workspaces` 时直接标 `Ambiguous` 回退全量。 | A | `internal/config/node_detect.go` | `v5.2.0` (`d2eb752`) |
| 2 | `NodeSharedPaths` 仅含根级 `package.json` / `tsconfig*.json` / `vitest.config.*` / `jest.config.*`，不含 `pnpm-workspace.yaml`、`turbo.json`、`nx.json` 及子包级配置。 | A | `internal/testplan/impact_node.go` | `v5.2.0` (`d2eb752`) |
| 3 | pnpm 通过根目录 `pnpm-workspace.yaml` 的 `packages` 列表（支持 glob 与 `!` 排除，根包始终隐式包含）定义 workspace，而非 `package.json.workspaces`。 | A | https://pnpm.io/settings | 2026-12-26 |
| 4 | npm 与 Yarn 支持 `package.json` 的 `workspaces` 数组格式及 `{ "packages": [...] }` 对象格式（Yarn Classic 曾含 `nohoist`）。 | B | npm / Yarn workspaces 官方文档（经检索核对；未拉取原始直链） | 2026-12-26 |
| 5 | Vitest 3.2+ 已废弃 `vitest.workspace.*`，改用根配置 `test.projects`（可混用目录 glob `'packages/*'` 与内联配置，未显式设 `root` 的内联 project 继承根 `root`）。 | A | https://github.com/vitest-dev/vitest/blob/main/docs/blog/vitest-3-2.md ; https://github.com/vitest-dev/vitest/blob/main/packages/vitest/src/node/projects/resolveProjects.ts | Vitest `>= 3.2` (`main`) |
| 6 | Vitest `getRelevantTestSpecifications` 通过 `AffectedModulesResolver` 按每个 `TestProject` 遍历 Vite 静态模块图筛选受影响 `TestSpecification`；`.ts`/`.mts`/`.cts` 默认被内联（`defaultInline`），但 `node_modules` 内的 `.mjs`/`.cjs.js` 默认外置（`depsExternal`）。 | A | https://github.com/vitest-dev/vitest/blob/main/packages/vitest/src/node/affected-modules.ts ; https://github.com/vitest-dev/vitest/blob/main/packages/vitest/src/node/resolver.ts | Vitest `main` (2026-12-26) |
| 7 | 编译型 monorepo 中，若下游包引用上游包的 `dist/` 构建产物而非 `src/` 源码，修改上游 `src/` 时 `vitest related` / `--changed` 无法追踪到下游测试，导致漏测或 `No test files found`。 | C | 社区 / GitHub issue 汇总（由证据 #6 `depsExternal` 机制印证） | 2026-12-26 |
| 8 | Jest 支持多 project 下 `--listTests --json --findRelatedTests` 与精确路径执行 `--runTestsByPath --json --outputFile`；但 `jest-haste-map` 的 `enableSymlinks` 默认为 `false`（pnpm 等符号链接布局下默认不追踪 symlink 依赖）。 | A | https://github.com/jestjs/jest/blob/main/packages/jest-core/src/runJest.ts ; https://github.com/jestjs/jest/blob/main/packages/jest-core/src/SearchSource.ts ; https://github.com/jestjs/jest/blob/main/packages/jest-haste-map/README.md | Jest 30 / `main` |
| 9 | pnpm 提供 `pnpm list -r --depth 0 --json` 与 `pnpm --filter ...{dir}`；Turborepo 提供 `turbo run test --dry=json` 与 `--affected`（默认基于 `main...HEAD` 而非任意树哈希），并通过 `dependsOn: ["^build"]` 声明跨包构建前置。 | A | https://pnpm.io/cli/list ; https://pnpm.io/filtering ; https://github.com/vercel/turborepo/blob/main/apps/docs/content/docs/reference/run.mdx ; https://github.com/vercel/turborepo/blob/main/apps/docs/content/docs/reference/configuration.mdx | 2026-12-26 |
| 10 | `#33` 跨语言问题跟踪帖当前 `0` 条用户评论，尚无真实用户报告被 Node `workspaces` 阻塞的最小复现。 | A | GitHub Issue `#33` (`comments: []`) | 2026-12-26 |

## 4. Conflicts & Gaps
- **YAML 解析与零依赖红线**：`go.mod` 仅有 `go-toml/v2` 与 `grove`/`x/text`；若需解析完整 `pnpm-workspace.yaml`（锚点、注释、多行 glob、catalog），要么调用 `pnpm list -r --depth -1 --json`（引入子进程延迟与本机 `pnpm` 依赖），要么仅做极窄子集解析并遇到未知语法 fail-closed 回退全量。
- **真实仓库形态分布（`UNVERIFIED`）**：尚未在真实目标用户仓中实测“单根 Vitest/Jest + `src/` 直引”与“`turbo` + `^build` 编译型”各自的占比。
- **基线语义冲突（`turbo --affected` vs DFS `baseline_tree`）**：`turbo --affected` 锚定 Git 分支差 `main...HEAD`，而 `dfs-cli` 锚定上一次已验证全量树哈希 `baseline_tree -> worktree`（含未提交改动）；直接委托 `turbo --affected` 会破坏 DFS 的锚定基线契约。

## 5. Architectural Implication & Options
| Option | Summary | Decision |
|---|---|---|
| **Route A — 安全修补 + 暂缓自动选测（YAGNI）** | 在 `DetectNodeRunner` 补齐 `pnpm-workspace.yaml` 检测（标 `Ambiguous` 要求审阅全量命令），并在 `NodeSharedPaths` 补齐 monorepo/子包级共享配置；多包选测暂走既有 `[tests.scopes]`。 | **Adopted（2026-12-26）** |
| **Route B — 单根 Vitest `projects` / Jest `projects` 窄切口** | 仅对单根 runner 开放 workspace 选测，并对 `dist/`/`exports`/`^build` 与 Jest `enableSymlinks: false` 加 fail-closed 全量回退护栏。 | Deferred（待 `#33` 出现真实需求时重开） |
| **Route C — 包级编排器适配器（`pnpm -r` / `npm -ws` / `turbo --dry=json`）** | 按包依赖闭包选测并聚合每包 `#104` 证据，处理 `^build` 与异构子包 runner。 | Rejected for now（与 Turbo/Nx 重叠且复杂度高） |

## 6. Retrieval Summary
- Calls made: repo 7 | context7 12 | external search 2 | Claims: A=8 B=1 C=1 UNVERIFIED=1
