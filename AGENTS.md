# Logview 协作指南

适用于整个仓库。开始前阅读 [README.md](README.md)，检查 `git status -sb` 和目标目录中的补充指令。保留用户已有改动，不要顺手重写无关文件。

## 从哪里开始

| 要改的行为 | 入口与职责 |
| --- | --- |
| 启动、参数、依赖组装 | `cmd/logview/main.go`：`run` 和 `install` |
| YAML 与默认值 | `internal/config/config.go`：`Defaults`、`Load`、`Validate` |
| 日志来源与轮转 | `internal/logsource/logsource.go`：`Catalog.List`、`Catalog.Resolve`、`TailFile`、`FollowFileFromEnd` |
| Docker Unix socket | `internal/dockersource/docker.go`：`Running`、`Tail`、`Follow` |
| GPU 采集和缓存 | `internal/gpu/gpu.go`：`Runner`、`Collector.Start`、`Latest` |
| HTTP、SSE 和内嵌页面 | `internal/httpserver/server.go` 和 `internal/httpserver/web/index.html` |
| systemd 与发布 | `internal/service/systemd.go`、`.github/workflows/release.yml` |

## 不破坏的边界

- 保持 Go 单文件部署。前端资源随 `go:embed` 编译，修改页面后重新构建；不要引入运行时 CDN 或额外服务。
- Web 接口只读。客户端只提交来源 ID，服务端用 `Catalog.Resolve` 校验。禁止按请求传入的路径打开文件、拼接 shell 命令或透传 Docker API。日志是非可信文本，使用 `textContent` 渲染。
- 历史读取必须能结束，实时流必须响应请求取消。切换来源、断开连接、轮转时释放文件、响应体、定时器和 goroutine。缓存有界，避免旧订阅覆盖新视图。
- 多浏览器共享一个 GPU 采集器，HTTP 请求只读快照。页面刷新间隔不修改采集周期。单个厂商失败时保留其他设备结果，不把不支持的指标当成零。
- 配置、命令行、路由、依赖或已知限制变化时同步更新 README。不要把尚未验证的硬件兼容性写成已支持。

## 开发与验证

1. 修复问题先复现并记录根因位置；行为变更先在对应包写失败的 `*_test.go` 用例，再实现最小修改，最后重构。用 `go test ./internal/logsource -run TestFollowFile -count=1` 等命令跑针对性测试。
2. 使用 `t.TempDir()`、`httptest`、假的 `gpu.Runner` 和注入的 `service.Manager.Systemctl`。测试不得修改宿主机服务、依赖真实日志或使用生产凭据。异步测试等待可观察事件并设置超时，不靠延长休眠掩盖竞态。
3. 只对修改过的 Go 文件执行 `gofmt -w`。代码变更提交前运行：

   ```sh
   go test ./...
   go test -race ./...
   go vet ./...
   git diff --check
   ```

4. 页面或流式接口改动按 README 的本机示例验证 `/web/`，覆盖追加、切换、轮转、回看与重连；检查键盘操作、焦点和错误提示。构建或平台改动按 README 交叉编译 Linux AMD64、ARM64。纯文档改动核对示例、链接和 Git 差异即可。
5. 单元测试、交叉构建和真实 Linux 验收分别报告。未获明确授权，不执行 `sudo`、安装或卸载服务、推送分支或发布标签。

## 提交

每完成一个独立功能并验证后单独提交，代码和对应测试一起提交。在 `main` 上先建工作分支。按路径暂存，检查 `git diff --cached --check` 和 `git diff --cached --stat`。不提交本机配置、日志、密钥或编译产物。交付时说明提交号、实际运行的检查及未验证事项。
