# Spring AI + MCP 四组件 Harness

[English](README.en.md) | **中文主版本**

这个 Harness 使用四个固定 revision 的真实上游仓库，不生成“Spring AI 风格”夹具：

```text
publisher/
├── projects/spring-ai-examples/
├── upstream/spring-ai/
├── upstream/mcp-java-sdk/
└── skills/spring-testing-skills/
```

具体 URL、revision 与物化路径记录在 [`repositories.lock`](repositories.lock)。主项目、Spring AI 集成、MCP Java SDK 和测试 Skill pack 分别拥有独立 Git ownership，因此是四个同级 LXP Component。

## 运行

前置条件：Bash、Git、Go 1.22+、tar、相邻的 `lxp` repository，以及访问 GitHub 的网络。首次运行会在 `${XDG_CACHE_HOME:-$HOME/.cache}/lxp-spring-ai-mcp` 创建四个完整 Git mirror；Spring AI 仓库及 mirrored Artifact 体积较大，运行时间和磁盘占用取决于网络与 Git 历史大小。

```bash
./harness/spring-ai-mcp/run.sh
```

可用环境变量：

- `LXP_HARNESS_CACHE`：上游 Git mirror cache；
- `LXP_HARNESS_ROOT`：本次运行输出目录；
- `LXP_HARNESS_PORT`：临时 Git daemon 端口，默认 `19418`；
- `LXP_REPOSITORY_ROOT`：`lxp` repository 路径，默认相邻的 `../lxp`。

Harness 会依次验证：

1. 从真实上游固定 revision 构造四个本地 Git remote；
2. 生成只有 locator + revision、没有 payload 的 `reference.lxpz`；
3. 在 remote 在线时成功导入 reference；
4. 生成同时包含相同 reference 与 embedded fallback 的 `mirrored.lxpz`；
5. 删除 publisher 和 remote 后，reference 导入失败并保留 `importing` retry state；
6. 在相同离线条件下，mirrored 从 Artifact payload 恢复四个 repository；
7. 检查每个恢复仓库的 `HEAD` 与固定 revision 完全一致。

## 边界

这是 Production `lxp` CLI 的真实 distribution Harness。它构建公开 CLI，并只通过 `lxp init/add/export/import` 完成旅程，不使用测试专用入口。

Spring AI 使用 Git LFS。`reference`/`mirrored` 将 `config.lfs_mode: pointer` 写入 Component，并在恢复时禁用 LFS filter，只物化 Git tree 中受追踪的 LFS pointer blob。外部 LFS object 不进入 Artifact，也不属于 mirrored fallback；embedded 仍拒绝任何 clean/smudge filter。

`v1alpha1` 不承诺兼容性，只面向可信 Artifact、可信 locator 和可信本地 Provider。临时 `git://127.0.0.1` locator 只用于可控地证明 reference outage 与 mirrored fallback，不是 Registry 或发布地址。
