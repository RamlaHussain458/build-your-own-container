# Build Your Own Container (in Go)

A tiny container runtime written in Go, built to understand what Docker actually does under the hood. It runs a command inside an isolated Linux environment using **namespaces**, **cgroups** and **pivot_root**, with Alpine Linux as the container's filesystem.

> **Educational project.** This is not secure and must not be used in production.

This project follows the tutorial **"Build Your Own Container Using Less than 100 Lines of Go"** by Julian Friedman (InfoQ, 2016), which is listed in the [build-your-own-x](https://github.com/codecrafters-io/build-your-own-x) collection. I extended it with fixes needed on modern Linux and a few extra isolation steps (see "What I added" below).

---

## What it does

Running one command starts a shell inside a sealed environment where:

- the **hostname** is different from your real machine (UTS namespace)
- the shell is **process number 1** and cannot see any host processes (PID namespace)
- the **filesystem** is Alpine Linux, and the host's files are completely hidden (mount namespace + `pivot_root`)
- the **filesystem changes are temporary**: the Alpine base is read-only, and each container gets its own writable layer (overlayfs) that is deleted when it exits
- the **root user is not real root**: user 0 inside the container is mapped to the unprivileged host user 100000 (user namespace)
- the **memory** is limited to 50 MB (cgroups v2)
- the **CPU** is limited to 20% of one core (cgroups v2)
- the **network** is isolated: the container has its own network stack, connected to the host by a virtual cable, and shares the host's internet connection (NAT)

## Demo

![Container runtime demonstration](screenshots/container-demo.png)

```text
$ sudo ./container run /bin/sh
/ # hostname
mycontainer
/ # cat /etc/os-release
...
PRETTY_NAME="Alpine Linux v3.25"
...
/ # ls /
bin  dev  etc  home  lib  media  mnt  opt  proc  root  run  sbin  srv  sys  tmp  usr  var
/ # ps
PID   USER     TIME  COMMAND
    1 root      0:00 /proc/self/exe child /bin/sh
    7 root      0:00 /bin/sh
   11 root      0:00 ps
/ # exit
```

Only three processes exist inside the container, while the host has dozens.

### Memory limit demo

The container is capped at 50 MB. A process that exceeds it is killed by the kernel, and `memory.events` records the kill.

![cgroup memory limit demo](screenshots/cgroup-memory-limit.png)

### CPU limit demo

The container is capped at 20% of one CPU core. A loop that tries to use 100% of a core is throttled by the kernel, and `top` shows it at 20%.

![CPU limit demo](screenshots/cpu-limit.png)

Output of `cat /sys/fs/cgroup/mycontainer/cpu.stat` after a 20 second busy loop:

```text
usage_usec 4021339
nr_periods 204
nr_throttled 200
throttled_usec 15983228
```

The loop wanted 20 seconds of CPU time but received about 4 seconds (20%). The kernel paused it for the other 16 seconds.

### Network namespace demo

The container has its own network interface (eth0, 10.200.0.2) and can ping the host (10.200.0.1) over a virtual cable. The host can ping the container too. Through NAT and public DNS servers, the container can also reach the internet. When the container exits, the cable and the NAT rule are removed automatically.

![Network namespace demo](screenshots/network.png)

### Internet access demo

With NAT and DNS set up, the container can ping public addresses, resolve names such as google.com and download package lists with apk update. A masquerade rule rewrites the container traffic, and the rule and the IP forwarding setting are restored when the container exits.

![Internet access demo](screenshots/nat.png)

### Image layers demo

The Alpine base in `./rootfs` is read-only. Each container gets its own writable layer (overlayfs). A file created or edited inside the container lands in that layer, the base stays unchanged, and the layer is deleted when the container exits.

![Image layers demo](screenshots/layers.png)

### User namespace demo

Root inside the container is not real root. The container sees user 0 and the ID map `0 100000 65536`, but on the host the same processes and files belong to the unprivileged user 100000. A file the container creates as root is owned by user 100000 on the host.

![User namespace demo](screenshots/userns.png)

## How it works

```text
sudo ./container run /bin/sh
        |
        v
  parent()   Re-executes this same program as "child",
             but inside NEW namespaces (UTS, PID, mount, network, user).
        |
        v
  child()    Now running as PID 1 inside those namespaces:
             1. Wait until the host has added us to the cgroup (memory and CPU limits)
             2. Set up the network (rename the virtual cable to eth0, give it an address)
             3. Make all mounts private (stop leaks to the host)
             4. Mount an overlay (read-only ./rootfs plus a writable layer) and build a minimal /dev from bind mounts
             5. pivot_root: the overlay becomes "/", old root moves to /oldrootfs
             6. Set the hostname
             7. Mount /proc and set the DNS servers
             8. Detach and delete /oldrootfs (the host filesystem disappears)
             9. Run the requested command (/bin/sh)
```

### Concepts used

| Concept | Go flag / call | What it isolates |
|---|---|---|
| UTS namespace | `CLONE_NEWUTS` | Hostname and domain name |
| PID namespace | `CLONE_NEWPID` | The list of process IDs (the container sees itself as PID 1) |
| Mount namespace | `CLONE_NEWNS` | The mount table, so the container can have its own filesystem |
| Network namespace | `CLONE_NEWNET` | Network interfaces, IP addresses and routes |
| User namespace | `CLONE_NEWUSER`, `UidMappings` | User and group IDs: container root (0) is host user 100000 |
| cgroups v2 | `memory.max`, `cpu.max` | How much memory and CPU the container may use |
| overlayfs | `mount -t overlay` | Stacks a writable layer on a read-only base, so changes never touch `./rootfs` |
| `pivot_root` | `syscall.PivotRoot` | Swaps the root filesystem for a new one |

## What I added beyond the original tutorial

- Remounting `/` as private so `pivot_root` works on modern systems (systemd shares mounts by default)
- Setting a custom hostname inside the container
- Mounting `/proc` so `ps` shows only the container's processes
- Unmounting and removing the old root so the host filesystem cannot be reached
- A cgroups v2 memory limit (50 MB), with the cgroup cleaned up when the container exits
- A minimal /dev (null, zero, random, urandom, tty) so ordinary tools work inside the container
- A cgroups v2 CPU limit (20% of one core)
- Exit codes from the contained command are passed through, like real container runtimes
- A network namespace with a virtual ethernet (veth) pair: the container is 10.200.0.2 and the host side is 10.200.0.1
- NAT and DNS: the container can reach the internet, and the NAT rule and IP forwarding setting are restored when it exits
- Image layers: the Alpine root filesystem is a read-only base layer, and an overlayfs (copy-on-write) writable layer is stacked on top for each container and deleted when it exits
- A user namespace: root inside the container is mapped to the unprivileged host user 100000, so a container escape would not give host root. The host sets up the cgroup, and /dev is built from bind mounts, because a user namespace cannot create device files
- Basic usage check and clearer error messages

## Requirements

- Linux, or **Windows with WSL2** (Ubuntu). It will not run on plain Windows or macOS, because namespaces and `pivot_root` are Linux kernel features.
- Go (installed with `sudo apt install golang-go`)
- Root access (`sudo`), because creating namespaces needs administrator privileges
- The `ip` command (package `iproute2`, preinstalled on Ubuntu), used to create the virtual network cable
- `iptables` (install with `sudo apt install iptables` if missing), used to share the host internet connection (NAT)
- A Linux kernel with overlayfs (included in WSL2 and standard Ubuntu), used for the writable layer
- A kernel with user namespaces enabled (the default on WSL2 and Ubuntu)
- Your home folder must let other users pass through it (`chmod o+x ~`), because container root is host user 100000, which has to reach the project folder
- An Alpine Linux mini root filesystem

## Setup

```bash
# 1. Clone the repo (inside your Linux home folder, NOT under /mnt/c)
git clone https://github.com/RamlaHussain458/build-your-own-container.git
cd build-your-own-container

# 2. Download and extract the Alpine root filesystem into ./rootfs
./setup-rootfs.sh

# 3. Build
go build -o container main.go
```

## Usage

```bash
sudo ./container run /bin/sh
```

Run it from the project folder, because the code looks for `./rootfs` relative to where you run it. Inside the container, try:

```bash
hostname                 # mycontainer
cat /etc/os-release      # Alpine Linux
ls /                     # Alpine's folders, not your host's
ps                       # only a few processes, shell is PID 1
ip addr                  # eth0 with 10.200.0.2
ping -c 2 10.200.0.1     # reach the host over the virtual cable
exit                     # leave the container
```

You can run other programs too, for example `sudo ./container run /bin/echo hello`. Note that Alpine has `/bin/sh` but not `bash`.

## Project structure

```text
build-your-own-container/
├── main.go          The whole container runtime
├── go.mod           Go module definition
├── setup-rootfs.sh  Downloads and extracts the Alpine root filesystem
├── README.md        This file
├── LICENSE          MIT license
├── screenshots/     Demo screenshots used in this README
└── .gitignore       Ignores rootfs/, containers/, the compiled binary and the Alpine download
```

## Limitations

This is a learning project, so many things real container engines do are missing:

- **Only memory and CPU are limited.** There are no disk or network limits.
- **Basic NAT only.** The container reaches the internet through one masquerade rule and public DNS servers (1.1.1.1 and 8.8.8.8). There is no firewall, no port forwarding and no IPv6.
- **Basic user namespace.** Container root is mapped to one fixed host user range (100000 to 165535). All files in rootfs are owned by container root, and there is no separate ID range per container.
- **No security hardening.** No dropped capabilities, no seccomp filter.
- **Only one base layer.** The Alpine base is a single read-only layer with one temporary writable layer on top. There is no image format, no layer caching and no way to save a container's changes as a new image.

## Troubleshooting

| Problem | Likely cause and fix |
|---|---|
| `panic: ... invalid argument` at `PivotRoot` | Mounts were still shared. Make sure the `MS_PRIVATE` remount line runs before it. |
| `operation not permitted` | You forgot `sudo`. |
| `no such file or directory` for `rootfs` | Run the program from the folder that contains `rootfs`. |
| `rootfs folder not found` | Run `./setup-rootfs.sh` to download the Alpine filesystem, and run the program from the project folder. |
| `panic: ... invalid argument` or `no such device` when mounting the overlay | Keep the project in the Linux home folder (not under `/mnt/c`), and check `grep overlay /proc/filesystems` lists overlay. |
| A leftover `containers/` folder after a crash | It only holds discarded writable layers. Delete it with `sudo rm -rf containers`. |
| `permission denied` when starting, or a panic in `mountOverlay` | The container root is host user 100000, which must be able to reach your project folder. Run `chmod o+x ~`, then check with `sudo -u nobody test -x "$PWD" && echo OK`. |
| Files in `rootfs` show as `nobody` inside the container | `rootfs` must be owned by user 100000. Run `sudo chown -R 100000:100000 rootfs` (the setup script does this for new downloads). |
| `exec: "/bin/bash": no such file` | Alpine does not include bash. Use `/bin/sh`. |
| `ps` shows nothing or errors | `/proc` was not mounted inside the container. |
| `ip: command not found` or `network setup failed` | Install the tool with `sudo apt install iproute2`. If it still fails, check that nothing else on your machine uses the 10.200.0.0/24 network. |
| `panic: network interface veth-cont never appeared` | The host side of the cable could not be created. Run with `sudo` and read any message printed just above the panic. |
| `warning: no internet access inside the container` | Install iptables with `sudo apt install iptables`, and make sure you run with `sudo`. |
| Pings by IP work but names like google.com fail | The DNS servers (1.1.1.1 and 8.8.8.8) may be blocked on your network. Change them in `setupDNS()` in main.go. |
| `go: command not found` under `sudo` | Build without sudo (`go build ...`), and only use `sudo` to run `./container`. |

## Roadmap

- [x] UTS, PID and mount namespaces
- [x] `pivot_root` into an Alpine root filesystem
- [x] Custom hostname and `/proc`
- [x] Hide the host filesystem
- [x] Memory limit with cgroups v2
- [x] CPU limit with cgroups v2
- [x] Network namespace with a virtual ethernet pair
- [x] Internet access for the container (NAT and DNS)
- [x] User namespace (map container root to an unprivileged host user)
- [x] Script to download and extract the rootfs automatically
- [x] Image layers with a copy-on-write filesystem

## Credits and further reading

- Julian Friedman, "Build Your Own Container Using Less than 100 Lines of Go", InfoQ (2016)
- [build-your-own-x](https://github.com/codecrafters-io/build-your-own-x) by CodeCrafters
- Linux man pages: `namespaces(7)`, `pivot_root(2)`, `mount(2)`, `cgroups(7)`

## License

MIT License. See the [LICENSE](LICENSE) file.

## Author

Ramla Hussain ([@RamlaHussain458](https://github.com/RamlaHussain458))
