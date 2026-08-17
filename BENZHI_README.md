# Benzhi 评测镜像说明

本项目是一个纯标准库 Go 项目，实现 Count-Min Sketch 频率估算服务。

## 项目用途

服务支持创建草图、按事件累加计数、查询频率估算、筛选重度击中者、合并参数一致的草图，以及根据误差预算推荐草图尺寸。HTTP 入口提供 `/healthz`、草图创建与管理、计数和查询接口；`--smoke-test` 会执行不依赖外部服务的端到端自检并自行退出。

## 标准命令

```bash
go build ./...
go run . --smoke-test
go test ./...
go vet ./...
go run . server --addr :8080
```

## Benzhi Docker 构建

`build_benzhi_docker.sh` 固定使用 `benzhi.Dockerfile`，接受镜像名和目标平台两个参数，默认分别为 `my-project` 与 `linux/amd64`：

```bash
bash ./build_benzhi_docker.sh go-task041-cmsketch:amd64 linux/amd64
bash ./build_benzhi_docker.sh go-task041-cmsketch:arm64 linux/arm64
```

镜像使用 `golang:1.26.3`，构建阶段执行 `go build ./...`，容器启动后进入 bash：

```bash
docker run -it go-task041-cmsketch:amd64
```

项目自身的 `Dockerfile` 用于构建可运行的最小 HTTP 服务镜像，支持 `--smoke-test` 作为容器自检入口。
