# 为 LXP 贡献

[English](CONTRIBUTING.en.md) | **中文**

感谢帮助改进官方 Go Git Provider。LXP 仍处于 public alpha；Provider contract 可能变化，生产采用前应谨慎评估。

## 开始之前

- 阅读 `README.md`、`AGENTS.md` 与主协议仓库的 `v1alpha1` 规范。
- 创建 Issue 或 Proposal 前先搜索已有讨论。
- 较大的协议、Schema、安全或兼容性修改应先创建 Issue，讨论设计与迁移影响。
- 疑似漏洞应使用 `SECURITY.md` 中的私下报告流程。

主协议仓库的规范与 Schema 定义可移植行为；本仓库不得自行扩展 wire format。

## 开发流程

1. Fork 仓库并创建聚焦的分支。
2. 提交最小且完整的修改；行为变化应同时包含测试和文档。
3. 保持 `AGENTS.md` 中的协议不变量。
4. 运行：

   ```bash
   go test -race ./...
   go vet ./...
   git diff --check
   ```

5. 使用清晰的 Conventional Commit，例如 `fix: reject unsafe archive paths`。
6. PR 应说明问题、方案、兼容或安全影响，以及完成的验证。

Embedded 恢复测试必须删除原始 Git source；通过 exporter-local 路径恢复不具备可移植性。

提交贡献即表示同意按仓库 `LICENSE` 中的 Apache License 2.0 授权。目前不要求 CLA。社区参与受 `CODE_OF_CONDUCT.md` 约束。
