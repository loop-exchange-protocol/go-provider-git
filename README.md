# LXP Git Provider

[English](README.en.md) | **中文主版本**

[![CI](https://github.com/loop-exchange-protocol/provider-git/actions/workflows/ci.yml/badge.svg)](https://github.com/loop-exchange-protocol/provider-git/actions/workflows/ci.yml)

这是 Loop Exchange Protocol 全局 contract `loop.exchange:git:v1` 的官方实现，当前使用 Go；其 implementation package 坐标为 `loop.exchange:provider-git:0.1.0-alpha.4`。每个 Git 仓库是独立 Component，由 Git index 决定哪些工作区变更进入下一代 Artifact；`lxp add` 自动初始化缺失 submodule，并递归注册为嵌套 Git Component。

## 能力

- 通过 `.git` 匹配已有仓库，并采用整个仓库 root
- Export 前把当前 `HEAD` 锁定为不可变 revision
- `Validate` 在写入前检查声明、payload 与 child boundary；幂等 `Apply` 使用临时 staging 协调目标 root
- 将 `lxp add` 路由为 Git index 操作，并报告原生 Git status
- 从 gitlink 发现 submodule；缺失 worktree 自动按 gitlink 锁定 revision 初始化，已恢复 child 通过幂等 `git submodule init` 补齐父仓 native config，且不 fetch/checkout；child path 路由到 child index，选择 child root 时同步父 gitlink
- Production Profile 与公开 CLI 完整支持 `reference`、`embedded` 与 `mirrored`
- 使用只包含当前 `HEAD` 可达历史的 Git bundle 与已暂存 patch，删除原始 remote 后仍可恢复
- `reference` 使用无内联凭据的网络 locator 与完整 commit ID；`mirrored` 先尝试 reference，失败后恢复相同 revision 的 embedded fallback
- `reference` 与 `mirrored` 要求 index 与 `HEAD` 一致；存在 staged selection 时必须先 commit，或改用 embedded
- Import 后恢复 Git index selection，而不是把已选择状态降级成 unstaged changes
- 在 checkout 前验证 bundle、tree、index 与 attributes，并移除临时 Artifact remote
- 子仓库独立交换 locator/revision/payload；父 bundle 不包含 child objects，Export 强校验 selected gitlink 与 child locked revision
- 拒绝 shallow repository、无法安全初始化或未注册的 submodule、gitlink revision mismatch、cross-symlink nested root、escaping symlink 与任意未声明的 clean/smudge filter
- Reference/mirrored 可显式声明 `lfs_mode: pointer`；恢复只产生 LFS pointer blob 且不执行 LFS filter，外部 LFS object 不属于 fallback
- 所有 Git 子进程继承 Context；没有调用方 deadline 时默认 5 分钟 timeout，并禁用 terminal、askpass 与 Git Credential Manager 的交互 prompt
- Embedded staged patch 在 Export 与 Import 两端统一限制为 256 MiB；超限 Export 直接失败，不会发布不可恢复 Artifact

Provider 不递归解释仓库内的任意 LXP marker；只解释 Git 原生 gitlink 并把 child root 交回 Core 注册。自动初始化只 checkout gitlink 已锁定的 commit，按 child 逐层进行，不会把已初始化 submodule 更新到远端新 revision；Import 在恢复 child content 前初始化父仓 submodule config，discovery 也会修复已存在 child 缺失的 config。两者都不隐式 fetch 或 checkout。Symlink 或非空 target collision 会失败。它不把本机路径、额外 branch/tag 或 Git-untracked 内容作为可移植内容。Artifact 仍属于可信输入；本实现不构成恶意仓库的安全沙箱。

## 使用

```go
import gitprovider "github.com/loop-exchange-protocol/provider-git"

p := gitprovider.New("/var/lib/lxp")
registry.Register(p)
```

`New` 返回实现 `lxp` 参考实现中 `Provider`、`Adopter`、`Tracker`、`NestedDiscoverer` 与 `BoundaryTracker` 接口的值。运行时需要 `git` 可执行文件。网络认证必须预先通过非交互 credential helper 或 SSH agent 提供；Provider 不会弹出 credential prompt。

同一实现也可作为 language-neutral Helper 独立运行：

```bash
go install ./cmd/lxp-provider-git
```

```yaml
implementation:
  source: helper
  package:
    namespace: loop.exchange
    name: provider-git
    version: 0.1.0-alpha.4
  command: [lxp-provider-git]
```

Helper 以 stdin/stdout NDJSON 精确握手，逐 request 继承 deadline，并在 Engine 命令结束时退出；它和 builtin 路径执行相同 Provider 代码。Artifact 不携带 executable、command 或安装授权。OCI Extension Package 由 EngineConfig 在本地显式 trust policy 下解析，不改变 Git contract。

真实 Spring AI、MCP Java SDK 与 Spring Testing Skills 的四 Component 旅程见 [Spring AI + MCP Harness](harness/spring-ai-mcp/README.md)。Harness 直接通过公开 `lxp` CLI 测试 reference 在线恢复、reference 离线失败和 mirrored 离线 fallback。

CLI 集成测试另用 parent/child/grandchild 三个真实 Git remote 覆盖从普通 parent clone 自动初始化递归 submodule，以及 reference、embedded、mirrored、offline fallback、child commit 与父 gitlink staged selection。

## 开发

```bash
go test -race ./...
go vet ./...
go build ./cmd/lxp-provider-git
```

本仓库源自协议孵化仓库；迁移依据见 [PROVENANCE.yaml](PROVENANCE.yaml)。协议和 wire format 位于 [loop-exchange-protocol](https://github.com/loop-exchange-protocol/loop-exchange-protocol)。
