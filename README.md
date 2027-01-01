# liveops

liveops 是一个 Linux 单机只读 Web 工具，用于跟踪本机文件和 Docker 容器日志、查看 GPU 状态。网页随 Go 程序一起打包，运行时无需安装 Go、Node.js 或独立 Web 服务器。

> **默认监听 `0.0.0.0:8080`，没有登录认证或内置 TLS。** 能连接到服务的人就能查看日志。请限制防火墙来源，或像下面的示例一样只监听本机，通过 SSH 隧道远程访问。

## 快速试用：只看文件日志

在 Linux 上运行 `uname -m`，从项目的 GitHub Releases 选择对应文件：`x86_64` 对应 `liveops-linux-amd64`，`aarch64` 对应 `liveops-linux-arm64`。将下载的文件重命名为 `liveops`，在该目录执行：

```sh
chmod +x ./liveops
demo=$(mktemp -d)
printf 'first line\n' > "$demo/app.log"
printf 'host: 127.0.0.1\nlog:\n  app: "%s/app.log"\n  docker_log: false\ngpu: false\n' "$demo" > "$demo/config.yaml"
printf '测试日志路径：%s/app.log\n' "$demo"
./liveops --config "$demo/config.yaml"
```

打开 `http://127.0.0.1:8080/web/`（访问 `/` 会跳转到这里），在 `app` 标签下应看到 `first line`。在另一个终端用启动时打印的实际路径执行 `printf 'second line\n' >> /实际路径/app.log`，检查新行是否出现。按 `Ctrl+C` 停止服务。

如果程序运行在远程服务器上，在本地执行 `ssh -N -L 18080:127.0.0.1:8080 用户名@服务器`，然后访问 `http://127.0.0.1:18080/web/`。

## 配置

`./liveops` 读取**当前工作目录**下的 `config.yaml`。也可执行 `./liveops --config /opt/liveops/config.yaml`。修改后重启生效。`./liveops --version` 打印版本号后退出，不读取配置；发布产物显示标签名（如 `liveops v1.0.0`），自行构建未注入时显示 `liveops dev`。即使显式指定的配置文件不存在，程序也会使用默认值，请先检查路径，避免意外对外监听。

```yaml
host: 127.0.0.1
port: 8080
last_log: 100
log:
  access: /var/log/nginx/access.log
  error: /var/log/nginx/error.log
  docker_log: true
gpu: true
```

| 配置项 | 默认值 | 说明 |
| --- | --- | --- |
| `host` | `0.0.0.0` | 监听地址；示例改为仅本机 |
| `port` | `8080` | 指定 1–65535 的端口 |
| `last_log` | `100` | 首次加载和页面保留的行数，建议设置为 1–10000 |
| `log.<别名>` | 无 | 标签名对应可读文件的绝对路径，也支持 `log.files.<别名>`；两处定义同一别名时启动报错 |
| `log.docker_log` | `true` | 是否枚举本机运行中的 Docker 容器 |
| `gpu` | `true` | 是否启动共享采集器；关闭后 `/api/gpu` 返回 404 |

`docker_log` 位于 `log` 下，`gpu` 位于顶层。`files` 和 `docker_log` 是 `log` 下的保留键。只配置允许所有访问者查看的日志，避免包含密钥、个人信息或可被其他用户替换的路径。

## 使用与排查

- **文件日志**：切换标签时先加载最近几行，再通过 SSE 接收新增内容。程序轮询同名文件以跟踪轮转。尚未写入换行符的行会等到换行后再显示，轮转或截断时立即显示。单行超过 64 KiB 时只保留前 64 KiB 并以 `…[truncated]` 结尾，Docker 日志同样处理。快速截断后立即写回、加载与订阅间隙或断线期间可能漏行；回看时旧行仍可能被移出。需要完整记录时请查原始日志。
- **Docker**：运行账户需能访问 `/var/run/docker.sock`；设置环境变量 `DOCKER_HOST=unix:///其他路径.sock` 可改用其他 Unix 套接字，`tcp://` 等非 Unix 地址会被忽略并回退到默认套接字。该权限通常等同于主机管理员权限，不要为方便而向所有用户开放套接字。未开 TTY 的容器日志按 Docker 的 8 字节帧头解帧，stdout 和 stderr 按到达顺序合并显示，不区分来源；开了 TTY 的容器日志按原文显示。实时订阅只接收订阅之后的新行，不重复历史行；加载与订阅之间或断线期间可能漏行。列出容器最多等待 3 秒，Docker 无响应时文件来源照常返回并附带告警。没有 Docker 时请设置 `log.docker_log: false`。
- **GPU**：按硬件安装对应驱动及 `nvidia-smi` 或 `xpu-smi`，确保运行账户能执行。页面显示型号、利用率、显存用量和总量、温度及功耗，不支持的指标显示 `—`。服务端启动后立即采集，目标周期为 1 秒，慢命令会延迟更新。浏览器可选择 1、2、5、10 秒读取共享快照，不改变采集周期。NVIDIA 设备编号取自 `nvidia-smi` 的 `index` 字段。命令失败时，`/api/gpu` 的 `errors` 会附带命令的标准错误输出。Intel 当前仅查询设备 `0`，命令及输出格式需在目标主机验证。
- **页面无数据**：检查 `GET /api/config` 的开关、`GET /api/sources` 的来源及告警、`GET /api/gpu` 的 `errors` 和 `updated_at`。若没有文件来源且 Docker 不可用，来源请求会失败，页面显示错误和“Retry”按钮，GPU 面板不受影响。通过反向代理时请同时转发 `/web/` 和 `/api/`，对 `/api/logs/stream` 关闭响应缓冲。
- **实时流（SSE）**：`/api/logs/stream` 每 20 秒发送一次 `: ping` 注释，防止代理因空闲断开连接；代理的读超时应大于 20 秒。来源无法跟踪（如文件不存在、Docker 不可用）时，服务端发送 `event: failure` 后结束连接，页面停止自动重连并显示“Retry”按钮；网络中断等临时错误仍由浏览器自动重连。全服务同时最多 64 个实时流；已满时新请求最多等待 2 秒（便于切换来源或重连时旧连接释放），仍无空位则返回 `503`，页面同样显示“Retry”。日志区离开底部后暂停自动滚动，新行仍在后台接收，按钮“Back to latest”显示新增行数，点击后回到底部。

## systemd 服务

在使用 systemd 的 Linux 主机上，先结束前台实例。将程序和配置放在固定、仅管理员可写的目录。当前 unit 未指定 `User=`，系统服务默认以 root 运行。安装会写入 `/etc/systemd/system/liveops.service`，引用现有程序、工作目录和配置路径，不复制文件；路径中的 `%` 会转义为 `%%`，避免被 systemd 当作说明符展开。

unit 启用了 `NoNewPrivileges=yes`、`ProtectSystem=strict`、`ProtectHome=read-only` 和 `PrivateTmp=yes`：服务只能读取文件系统，`/home` 只读，且看到的是私有的 `/tmp`。因此日志不要放在 `/tmp` 或 `/var/tmp` 下；程序、配置或工作目录位于这两个目录下时，`install` 会直接拒绝。前面“快速试用”中的临时目录只适合前台运行。这些选项尚未在真实 systemd 主机上验收 Docker 套接字和 GPU 命令的访问。

```sh
sudo ./liveops install --config "$PWD/config.yaml"
systemctl status liveops
journalctl -u liveops -n 50 --no-pager
```

程序收到 `SIGINT` 或 `SIGTERM`（如 `systemctl stop`）时停止接收新连接、结束实时流和 GPU 采集，最多等待 5 秒后以状态码 0 退出。安装时立即启动并设置开机自启。修改配置后执行 `sudo systemctl restart liveops`。如需卸载，执行 `sudo ./liveops uninstall`，程序会停止并禁用服务、移除 unit，保留配置和可执行文件。

## 从源码构建

使用 Go 1.23 或兼容的更新版本，在仓库根目录执行：

```sh
go test ./...
go test -race ./...
go vet ./...
go build -o liveops ./cmd/liveops
```

交叉编译 Linux 单文件产物，`version` 可替换为要注入的版本号：

```sh
version=dev
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "-X main.version=$version" -o "liveops-linux-$arch" ./cmd/liveops
done
```

每次推送和 Pull Request 会运行 [CI 工作流](.github/workflows/ci.yml)：`gofmt -l`、`go vet`、`go test -race` 和 `govulncheck`。推送匹配 `v*.*.*` 的标签（如 `v1.0.0`）会触发 [发布工作流](.github/workflows/release.yml)。测试和 `go vet` 通过后才构建两个架构的文件，以标签名注入版本号，并与 `SHA256SUMS` 一起上传。下载后可在同一目录执行 `sha256sum --ignore-missing -c SHA256SUMS` 校验。交叉编译成功不代表真实 Docker、GPU 或 systemd 已通过验收。开发约定见 [AGENTS.md](AGENTS.md)。
