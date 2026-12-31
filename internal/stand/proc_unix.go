//go:build unix

package stand

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const canRun = true

// group gives the browser a process group of its own, so that all of its parts can be ended together.
func group(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// endGroup ends every process of the group of a browser that this program has started.
func endGroup(pid int) {
	if pid > 1 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

// members lists the processes of a group on Linux.
func members(pgid int) []int {
	if runtime.GOOS != "linux" {
		return nil
	}
	out := []int{}
	ds, _ := os.ReadDir("/proc")
	for _, d := range ds {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + d.Name() + "/stat")
		if err != nil {
			continue
		}
		i := bytes.LastIndexByte(b, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(string(b[i+1:]))
		if len(f) > 2 && f[2] == strconv.Itoa(pgid) && f[0] != "Z" {
			out = append(out, pid)
		}
	}
	return out
}

// memory is what a browser uses alone, in megabytes. It is known on Linux only.
func memory(pgid int) int64 {
	var pages int64
	for _, pid := range members(pgid) {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
		if err != nil {
			continue
		}
		f := strings.Fields(string(b))
		if len(f) > 2 {
			r, _ := strconv.ParseInt(f[1], 10, 64)
			s, _ := strconv.ParseInt(f[2], 10, 64)
			pages += r - s
		}
	}
	return pages * int64(os.Getpagesize()) >> 20
}

// sweep ends browsers that an earlier run of this stand has left behind, and deletes their folders.
// A process is only touched when its command line names a folder inside of ours.
func sweep(dir string) int {
	n := 0
	if runtime.GOOS == "linux" {
		ds, _ := os.ReadDir("/proc")
		for _, d := range ds {
			pid, err := strconv.Atoi(d.Name())
			if err != nil || pid == os.Getpid() {
				continue
			}
			b, _ := os.ReadFile("/proc/" + d.Name() + "/cmdline")
			for _, a := range strings.Split(string(b), "\x00") {
				if v, ok := strings.CutPrefix(a, "--user-data-dir="); ok && strings.HasPrefix(v, dir+string(filepath.Separator)) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					n++
				}
			}
		}
		if n > 0 {
			time.Sleep(200 * time.Millisecond)
		}
	}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if e.IsDir() && strings.HasPrefix(e.Name(), "s-") {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
	return n
}

// only makes sure that one stand uses a folder.
func only(dir string) (func(), bool) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		_ = f.Close()
		return nil, false
	}
	return func() { _ = f.Close() }, true
}
