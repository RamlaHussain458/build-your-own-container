# Build Your Own Container

A tiny container runtime in Go, built by following the InfoQ tutorial
"Build Your Own Container Using Less than 100 Lines of Go".

It uses Linux namespaces (UTS, PID, mount) and pivot_root to run a
command inside an isolated Alpine Linux filesystem.

## Run it (Linux or WSL2)
1. Download an Alpine minirootfs and extract it into ./rootfs
2. go build -o container main.go
3. sudo ./container run /bin/sh
