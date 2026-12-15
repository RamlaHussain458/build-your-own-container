package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	cgroupRoot  = "/sys/fs/cgroup"
	cgroupName  = "mycontainer"
	memoryLimit = 50 * 1024 * 1024 // 50 MB, written in bytes
	cpuQuota    = 20000            // microseconds of CPU time allowed...
	cpuPeriod   = 100000           // ...in every 100000 microsecond window (20% of one core)

	hostVeth  = "veth-host" // the host's end of the virtual cable
	childVeth = "veth-cont" // the container's end (renamed to eth0 inside)
	hostIP    = "10.200.0.1"
	hostCIDR  = hostIP + "/24"
	childCIDR = "10.200.0.2/24"
	subnet    = "10.200.0.0/24"

	ipForwardFile = "/proc/sys/net/ipv4/ip_forward"

	layersDir = "containers"    // where each container's writable layer lives
	envRunDir = "CONTAINER_DIR" // how the parent tells the child which folder to use
)

// natRule disguises the container's outgoing traffic as coming from the host.
var natRule = []string{"POSTROUTING", "-s", subnet, "!", "-d", subnet, "-j", "MASQUERADE"}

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

	// Make a private folder for this container's writable layer
	runDir, err := filepath.Abs(filepath.Join(layersDir, strconv.Itoa(os.Getpid())))
	if err != nil {
		exitWith(err)
	}
	for _, sub := range []string{"upper", "work", "merged"} {
		if err := os.MkdirAll(filepath.Join(runDir, sub), 0755); err != nil {
			exitWith(err)
		}
	}

	cmd := exec.Command("/proc/self/exe", append([]string{"child"}, os.Args[2:]...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUTS | syscall.CLONE_NEWPID | syscall.CLONE_NEWNS | syscall.CLONE_NEWNET,
	}
	// Tell the child which folder holds its writable layer
	cmd.Env = append(os.Environ(), envRunDir+"="+runDir)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	// Start the child without waiting, so we learn its process ID
	if err := cmd.Start(); err != nil {
		os.RemoveAll(runDir)
		exitWith(err)
	}

	// Connect the container to the host with a virtual network cable
	if err := setupHostNetwork(cmd.Process.Pid); err != nil {
		fmt.Println("network setup failed:", err)
		cmd.Process.Kill()
		cmd.Wait()
		os.Remove(filepath.Join(cgroupRoot, cgroupName))
		os.RemoveAll(runDir)
		os.Exit(1)
	}

	// Share the host's internet connection with the container (NAT)
	oldForward, natErr := enableNAT()
	if natErr != nil {
		fmt.Println("warning: no internet access inside the container:", natErr)
	}

	err = cmd.Wait()

	// The container has stopped, so undo what we set up on the host
	disableNAT(oldForward)
	os.Remove(filepath.Join(cgroupRoot, cgroupName))

	// Throw away the container's writable layer
	os.RemoveAll(runDir)

	if err != nil {
		exitWith(err)
	}
}

// child runs inside the new namespaces and sets up the container world.
func child() {
	// These must happen BEFORE pivot_root, while /sys/fs/cgroup and the
	// host's "ip" tool are still visible
	cgroup()
	setupChildNetwork()

	must(syscall.Mount("", "/", "", syscall.MS_PRIVATE|syscall.MS_REC, ""))

	// Stack the writable layer on top of the read-only rootfs
	merged := mountOverlay()

	must(os.MkdirAll(filepath.Join(merged, "oldrootfs"), 0700))
	must(syscall.PivotRoot(merged, filepath.Join(merged, "oldrootfs")))
	must(os.Chdir("/"))
	must(syscall.Sethostname([]byte("mycontainer")))
	must(syscall.Mount("proc", "/proc", "proc", 0, ""))
	setupDev()
	setupDNS()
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

// mountOverlay combines the read-only ./rootfs (the base layer) with an empty writable
// layer using overlayfs. Changes go to the writable layer, and the base is never touched.
// It returns the folder where the combined filesystem appears.
func mountOverlay() string {
	runDir := os.Getenv(envRunDir)
	if runDir == "" {
		panic(envRunDir + " is not set")
	}
	os.Unsetenv(envRunDir) // do not leak this setting into the container

	lower, err := filepath.Abs("rootfs")
	must(err)
	upper := filepath.Join(runDir, "upper")
	work := filepath.Join(runDir, "work")
	merged := filepath.Join(runDir, "merged")

	options := fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s", lower, upper, work)
	must(syscall.Mount("overlay", merged, "overlay", 0, options))
	return merged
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

// ip runs the "ip" command (from the iproute2 package) with the given arguments.
func ip(args ...string) error {
	out, err := exec.Command("ip", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ip %v: %v: %s", args, err, out)
	}
	return nil
}

// iptables runs the "iptables" command with the given arguments.
func iptables(args ...string) error {
	out, err := exec.Command("iptables", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("iptables %v: %v: %s", args, err, out)
	}
	return nil
}

// enableNAT lets the host forward packets and share its internet connection.
// It returns the old forwarding setting so it can be restored afterwards.
func enableNAT() (string, error) {
	old, err := os.ReadFile(ipForwardFile)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(ipForwardFile, []byte("1"), 0644); err != nil {
		return "", err
	}

	// Add the masquerade rule only if it is not there already
	check := append([]string{"-t", "nat", "-C"}, natRule...)
	if iptables(check...) != nil {
		add := append([]string{"-t", "nat", "-A"}, natRule...)
		if err := iptables(add...); err != nil {
			return string(old), err
		}
	}
	return string(old), nil
}

// disableNAT removes the firewall rule and restores the old forwarding setting.
func disableNAT(oldForward string) {
	del := append([]string{"-t", "nat", "-D"}, natRule...)
	iptables(del...)
	if old := strings.TrimSpace(oldForward); old != "" {
		os.WriteFile(ipForwardFile, []byte(old), 0644)
	}
}

// setupHostNetwork runs on the host. It creates the virtual cable (a veth pair),
// moves one end into the container's network namespace, and configures the other.
func setupHostNetwork(pid int) error {
	// Remove a leftover cable from an earlier crashed run (error ignored)
	exec.Command("ip", "link", "del", hostVeth).Run()

	steps := [][]string{
		{"link", "add", hostVeth, "type", "veth", "peer", "name", childVeth},
		{"link", "set", childVeth, "netns", strconv.Itoa(pid)},
		{"addr", "add", hostCIDR, "dev", hostVeth},
		{"link", "set", hostVeth, "up"},
	}
	for _, step := range steps {
		if err := ip(step...); err != nil {
			return err
		}
	}
	return nil
}

// setupChildNetwork runs inside the container. It waits for its end of the cable
// to arrive, then names it eth0, gives it an address and switches it on.
func setupChildNetwork() {
	found := false
	for i := 0; i < 50; i++ { // wait up to 5 seconds
		if err := ip("link", "show", childVeth); err == nil {
			found = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !found {
		panic("network interface " + childVeth + " never appeared")
	}

	steps := [][]string{
		{"link", "set", "lo", "up"},
		{"link", "set", childVeth, "name", "eth0"},
		{"addr", "add", childCIDR, "dev", "eth0"},
		{"link", "set", "eth0", "up"},
		{"route", "add", "default", "via", hostIP},
	}
	for _, step := range steps {
		must(ip(step...))
	}
}

// setupDNS tells the container which servers turn names like google.com into addresses.
func setupDNS() {
	must(os.WriteFile("/etc/resolv.conf", []byte("nameserver 1.1.1.1\nnameserver 8.8.8.8\n"), 0644))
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
