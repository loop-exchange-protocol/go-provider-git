# LXP Go Git Provider

[English](README.en.md) | **中文主版本**

这是 Loop Exchange Protocol 的官方 Go `git@v1` Provider 实现。它把 Git 仓库作为一个不透明 Component root，由 Git index 决定哪些工作区变更进入下一代 Artifact。

## 能力

- 通过 `.git` 匹配已有仓库，并采用整个仓库 root
- 解析 branch、tag 或 commit 为不可变 revision
- 使用 detached worktree 物化内容
- 将 `lxp add` 路由为 Git index 操作，并报告原生 Git status
- Production Profile 只支持 `embedded` distribution
- 使用只包含当前 `HEAD` 可达历史的 Git bundle 与已暂存 patch，删除原始 remote 后仍可恢复
- Import 后恢复 Git index selection，而不是把已选择状态降级成 unstaged changes
- 在 checkout 前验证 bundle、tree、index 与 attributes，并移除临时 Artifact remote
- 拒绝 shallow repository、submodule/gitlink、escaping symlink 与 clean/smudge filter（包括 Git LFS）

Provider 不递归解释仓库内的 LXP marker，也不把本机路径、额外 branch/tag 或 Git-untracked 内容作为可移植内容。Artifact 仍属于可信输入；本实现不构成恶意仓库的安全沙箱。

## 使用

```go
import gitprovider "github.com/loop-exchange-protocol/go-provider-git"

p := gitprovider.New("/var/lib/lxp")
registry.Register(p)
```

`New` 返回实现 Go SDK `Provider`、`Adopter` 与 `Tracker` 接口的值。运行时需要 `git` 可执行文件。

## 开发

```bash
go test -race ./...
go vet ./...
```

本仓库源自协议孵化仓库；迁移依据见 [PROVENANCE.yaml](PROVENANCE.yaml)。协议和 wire format 位于 [loop-exchange-protocol](https://github.com/loop-exchange-protocol/loop-exchange-protocol)。
