package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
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
	cmd := exec.Command("/proc/self/exe", append([]string{"child"}, os.Args[2:]...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		// New hostname space, new process-ID space, new mount space
		Cloneflags: syscall.CLONE_NEWUTS | syscall.CLONE_NEWPID | syscall.CLONE_NEWNS,
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		fmt.Println("ERROR", err)
		os.Exit(1)
	}
}

// child runs inside the new namespaces and sets up the container world.
func child() {
	// Stop our mounts from leaking to the host (needed by pivot_root on modern systems)
	must(syscall.Mount("", "/", "", syscall.MS_PRIVATE|syscall.MS_REC, ""))

	// pivot_root needs the new root to be a mount point, so bind it onto itself
	must(syscall.Mount("rootfs", "rootfs", "", syscall.MS_BIND|syscall.MS_REC, ""))
	must(os.MkdirAll("rootfs/oldrootfs", 0700))

	// Swap the root: "rootfs" becomes "/", the old root moves to /oldrootfs
	must(syscall.PivotRoot("rootfs", "rootfs/oldrootfs"))
	must(os.Chdir("/"))

	// Give the container its own hostname
	must(syscall.Sethostname([]byte("mycontainer")))

	// Mount /proc so tools like "ps" work
	must(syscall.Mount("proc", "/proc", "proc", 0, ""))

	// Hide the host filesystem completely
	must(syscall.Unmount("/oldrootfs", syscall.MNT_DETACH))
	must(os.Remove("/oldrootfs"))

	// Finally run the command the user asked for
	cmd := exec.Command(os.Args[2], os.Args[3:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		fmt.Println("ERROR", err)
		os.Exit(1)
	}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
