# Logview

Logview is a single-host, read-only web interface for configured file logs, running Docker containers, and NVIDIA / Intel GPU status. The UI is embedded in the Go executable.

## Run

```sh
./logview --config config.yaml
```

The default configuration binds to `0.0.0.0:8080`. There is no authentication. Restrict access with a firewall or bind to `127.0.0.1` and use an SSH tunnel on untrusted networks. Docker socket access is highly privileged; run only in a trusted environment.

Example configuration:

```yaml
host: 0.0.0.0
port: 8080
last_log: 100
log:
  file1: /var/log/nginx/access.log
  docker_log: true
gpu: true
```

Every log file path must be absolute and is allowlisted by its YAML key. If the file is absent, defaults are used. `DOCKER_HOST=unix:///path/to/docker.sock` overrides the default Docker socket path. GPU collection runs `nvidia-smi` and `xpu-smi` once per second; browser refresh settings change only that browser's display polling.

## systemd

Run `sudo ./logview install [--config /absolute/path/config.yaml]` from the intended working directory. The unit uses the current executable and working directory; keep both paths stable after installation. `sudo ./logview uninstall` disables the service and removes its unit while preserving configuration.

## Build and tests

```sh
go test ./...
go test -race ./...
go vet ./...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o logview-linux-amd64 ./cmd/logview
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o logview-linux-arm64 ./cmd/logview
```

Pushing a `vX.Y.Z` tag runs tests and vet first, then builds and publishes both Linux binaries to a GitHub Release.
