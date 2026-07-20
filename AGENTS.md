# 仓库工作约定

[English](AGENTS.en.md) | **中文**

本仓库只实现 LXP `loop.exchange:git:v1` Provider。协议 wire model 与 Provider 接口来自 `lxp`，不得在这里复制或分叉。

修改行为时必须保持以下不变量：

- Git revision 在导出前固定为不可变 commit。
- `Add` 只使用 Git index 选择语义。
- embedded Artifact 删除原 remote 后仍可恢复，并保留 Git index selection。
- Production Profile 支持 reference、embedded 与 mirrored；`lxp add` 按 gitlink 锁定 revision 自动初始化缺失 submodule，并递归注册为独立嵌套 Component，但不得更新已初始化 submodule 到远端新 revision。Import 与 discovery 必须用幂等 `git submodule init` 保持父仓 native config 与已恢复 child 一致，且不得因此 fetch 或 checkout。父 bundle 不携带 child objects，Export 必须验证 gitlink/child revision；无法安全初始化、未注册 submodule 与逃逸 symlink 失败，只有声明的 LFS pointer 模式可接受 filter attribute。
- 不执行 Artifact 携带的 Provider 代码，不记录 secret。独立 `lxp-provider-git` 只通过 stdin/stdout NDJSON Helper 协议激活，必须精确核验 contract/implementation，继承 request deadline，并把 stdout 留给协议。
- 所有 Git 子进程必须继承调用方 Context；调用方没有 deadline 时使用有限默认 timeout。禁用 terminal/askpass credential prompt，诊断输出必须有界。
- Embedded staged patch 的 Export 与 Import 必须共享同一个 256 MiB 上限，Provider 不得生成自身无法恢复的 Artifact。
- `Validate` 不得写 Component 内容；`Apply` 必须幂等、可重试，并且只清理或重建自己拥有的 root，不依赖 Core rollback。
- `Contract()` 与 `Implementation()` 必须分别返回 `loop.exchange:git:v1` 和当前发布的精确 package 坐标，供 EngineConfig binding 核验。

提交前运行：

```bash
gofmt -w *.go cmd/lxp-provider-git/*.go
go test -race ./...
go vet ./...
git diff --check
```

行为变化必须同时更新测试和中英文文档。使用 Conventional Commit；公开协作后保留作者与 `Co-authored-by` credit。
