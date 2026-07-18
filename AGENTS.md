# 仓库工作约定

[English](AGENTS.en.md) | **中文**

本仓库只实现 LXP `git@v1` Provider。协议 wire model 与 Provider 接口来自 `go-sdk`，不得在这里复制或分叉。

修改行为时必须保持以下不变量：

- Git revision 在导出前固定为不可变 commit。
- `Add` 只使用 Git index 选择语义。
- embedded Artifact 删除原 remote 后仍可恢复，并保留 Git index selection。
- Production Profile 支持 reference、embedded 与 mirrored；embedded 不携带额外 refs，三种形式都拒绝 submodule 与逃逸 symlink，只有声明的 LFS pointer 模式可接受 filter attribute。
- 不执行 Artifact 携带的 Provider 代码，不记录 secret。

提交前运行：

```bash
gofmt -w *.go
go test -race ./...
go vet ./...
git diff --check
```

行为变化必须同时更新测试和中英文文档。使用 Conventional Commit；公开协作后保留作者与 `Co-authored-by` credit。
