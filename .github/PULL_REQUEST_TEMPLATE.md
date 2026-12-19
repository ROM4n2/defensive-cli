## Summary / 变更摘要

<!-- EN: What does this PR do? Link the issue: Fixes #<id>
     中文：这个 PR 做了什么？关联的 issue：Fixes #<id> -->

## Type of change / 变更类型

- [ ] Bug fix (non-breaking) / Bug 修复（兼容既有行为）
- [ ] New feature (non-breaking) / 新功能（兼容既有行为）
- [ ] Breaking change (explain migration and mark in CHANGELOG) / 不兼容变更（需说明迁移方式并在 CHANGELOG 标注）
- [ ] Docs / tests / internal refactor / 文档、测试或内部重构

## Verification / 验证

- [ ] Ran `pytest -q` locally / 本地已运行 `pytest -q`
- [ ] Ran `dfs-cli check --mode ci` locally / 本地已运行 `dfs-cli check --mode ci`
- [ ] Ran `pytest -q tests/e2e_cli.py` if Git hooks / `install` / Stop checks are touched / 涉及 Git 钩子、`install` 或 Stop 检查时已运行 `pytest -q tests/e2e_cli.py`
- [ ] Updated `CHANGELOG.md` for behavior changes (if applicable) / 行为变化已同步更新 `CHANGELOG.md`（如适用）

## Invariants / 不变量核对

- [ ] Exit codes remain binary: `0` allow / `1` block / 退出码仍为二元：`0` 放行 / `1` 阻断
- [ ] Blocking paths still print `[BLOCK]` (cause) + `[NEXT]` (action) / 阻断路径仍输出 `[BLOCK]`（原因）+ `[NEXT]`（下一步）两行
- [ ] Runtime state still lives in `<git-dir>/dfs-state.json`; no receipts written into the worktree / 运行态仍写入 `<git-dir>/dfs-state.json`，未向工作区写回执
- [ ] No third-party runtime dependencies added (stdlib only) / 未引入第三方运行时依赖（仅标准库）
- [ ] No scripts vendored into target repos; hooks still call `dfs-cli` from `PATH` / 未向目标仓库 vendor 任何脚本，钩子仍从 `PATH` 调用 `dfs-cli`
- [ ] Touched scripts / hooks keep LF line endings and no BOM / 涉及的脚本或钩子保持 LF 换行且无 BOM

## Notes / 备注

<!-- EN: Review focus, known trade-offs, follow-ups. / 中文：审查关注点、已知取舍或后续工作。 -->
