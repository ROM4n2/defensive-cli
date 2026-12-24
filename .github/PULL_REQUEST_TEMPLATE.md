## Summary / 变更摘要

<!-- What changed, why, and linked issue (if any) / 变更、原因与关联 issue -->

## Evidence / 验证

<!-- List actual commands, results, and any unverified boundaries. Docs-only changes: record link/content checks. / 实际验证命令、结果与未验证边界。纯文档记录链接和内容检查。 -->

- [ ] Relevant tests or documentation checks passed / 相关测试或文档检查通过
- [ ] Hook, install or Stop changes verified via `go test -count=1 ./tests/e2e` (if applicable) / 涉及钩子、安装或 Stop 时验证真实入口
- [ ] `FEATURES.md` and `CHANGELOG.md` updated for user-visible behavior changes (if applicable) / 功能与行为变化已同步功能清单及日志

## Contract / 契约

<!-- Note breaking changes or ADR changes explicitly. Preserve all invariants in AGENTS.md. / 说明不兼容或 ADR 变更；遵守 AGENTS.md 的所有不变量。 -->

- [ ] No weakened tests or gates; receipt scope remains truthful / 未削弱测试和门禁，回执范围真实
