package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

const (
	cgroupRoot  = "/sys/fs/cgroup"
	cgroupName  = "mycontainer"
	memoryLimit = 50 * 1024 * 1024 // 50 MB, written in bytes
	cpuQuota    = 20000            // microseconds of CPU time allowed...
	cpuPeriod   = 100000           // ...in every 100000 microsecond window (20% of one core)
)

func main() {
	if len(os.Args) < 3 {
		fmt.Println("usage: sudo ./container run <command> [args...]")
		os.Exit(1)
	}
	switch os.Args[1] {
	case "run":
		parent()
	case "child":
		child()
	default:
		fmt.Println("unknown command:", os.Args[1])
		os.Exit(1)
	}
}

// parent re-runs this same program as "child", inside new namespaces.
func parent() {
	// Check that the root filesystem exists before doing anything else
	if _, err := os.Stat("rootfs"); err != nil {
		fmt.Println("rootfs folder not found. Run ./setup-rootfs.sh first.")
		os.Exit(1)
	}

	cmd := exec.Command("/proc/self/exe", append([]string{"child"}, os.Args[2:]...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUTS | syscall.CLONE_NEWPID | syscall.CLONE_NEWNS,
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err := cmd.Run()

	// The container has stopped, so remove its cgroup folder (errors ignored)
	os.Remove(filepath.Join(cgroupRoot, cgroupName))

	if err != nil {
		exitWith(err)
	}
}

// child runs inside the new namespaces and sets up the container world.
func child() {
	// Must happen BEFORE pivot_root, while /sys/fs/cgroup is still visible
	cgroup()

	must(syscall.Mount("", "/", "", syscall.MS_PRIVATE|syscall.MS_REC, ""))
	must(syscall.Mount("rootfs", "rootfs", "", syscall.MS_BIND|syscall.MS_REC, ""))
	must(os.MkdirAll("rootfs/oldrootfs", 0700))
	must(syscall.PivotRoot("rootfs", "rootfs/oldrootfs"))
	must(os.Chdir("/"))
	must(syscall.Sethostname([]byte("mycontainer")))
	must(syscall.Mount("proc", "/proc", "proc", 0, ""))
	setupDev()
	must(syscall.Unmount("/oldrootfs", syscall.MNT_DETACH))
	must(os.Remove("/oldrootfs"))

	cmd := exec.Command(os.Args[2], os.Args[3:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		exitWith(err)
	}
}

// exitWith exits quietly with the command's own exit code.
// Any other kind of error is printed and exits with code 1.
func exitWith(err error) {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		if code < 0 { // -1 means the command was ended by a signal
			code = 1
		}
		os.Exit(code)
	}
	fmt.Println("ERROR", err)
	os.Exit(1)
}

// cgroup creates a cgroup (a folder), sets memory and CPU limits, and puts this process in it.
func cgroup() {
	// Switch on the memory and cpu controllers for child cgroups (ignore if already on)
	_ = os.WriteFile(filepath.Join(cgroupRoot, "cgroup.subtree_control"), []byte("+memory"), 0700)
	_ = os.WriteFile(filepath.Join(cgroupRoot, "cgroup.subtree_control"), []byte("+cpu"), 0700)

	dir := filepath.Join(cgroupRoot, cgroupName)
	must(os.MkdirAll(dir, 0755))

	// The memory limit, in bytes
	must(os.WriteFile(filepath.Join(dir, "memory.max"), []byte(strconv.Itoa(memoryLimit)), 0700))

	// Forbid swap too, so the process cannot dodge the limit (ignore if unsupported)
	_ = os.WriteFile(filepath.Join(dir, "memory.swap.max"), []byte("0"), 0700)

	// The CPU limit, written as "<quota> <period>"
	cpuMax := fmt.Sprintf("%d %d", cpuQuota, cpuPeriod)
	must(os.WriteFile(filepath.Join(dir, "cpu.max"), []byte(cpuMax), 0700))

	// Writing "0" means "the process doing the writing", so we join the cgroup
	must(os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte("0"), 0700))
}

// setupDev mounts an in-memory filesystem on /dev and creates basic device files.
func setupDev() {
	must(syscall.Mount("tmpfs", "/dev", "tmpfs", syscall.MS_NOSUID|syscall.MS_STRICTATIME, "mode=755"))

	devices := []struct {
		name  string
		major int
		minor int
	}{
		{"null", 1, 3},
		{"zero", 1, 5},
		{"random", 1, 8},
		{"urandom", 1, 9},
		{"tty", 5, 0},
	}

	for _, d := range devices {
		path := "/dev/" + d.name
		// The device number combines the major and minor numbers
		dev := d.major<<8 | d.minor
		must(syscall.Mknod(path, syscall.S_IFCHR|0666, dev))
		// Make sure anyone can use it (mknod can be affected by umask)
		must(os.Chmod(path, 0666))
	}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
