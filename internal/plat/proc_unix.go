//go:build !windows

package plat

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// HideWindow keeps a console window from flashing up on Windows; nothing to do elsewhere.
func HideWindow(cmd *exec.Cmd) {}

// GroupAttrs starts a job in its own process group, so a stop reaches everything it started.
func GroupAttrs(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func detachAttrs(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func detachLine(line, dir string) bool { return Detach([]string{"sh", "-c", line}, dir) }

func fileID(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Ino == 0 {
		return ""
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
}

// ProcessAlive says whether a process runs; a zombie (finished, not yet reaped) counts as gone.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	switch err := syscall.Kill(pid, 0); err {
	case nil:
	case syscall.EPERM:
		return true
	default:
		return false
	}
	if Linux {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			return false
		}
		text := string(data)
		fields := strings.Fields(text[strings.LastIndex(text, ")")+1:])
		return len(fields) == 0 || fields[0] != "Z"
	}
	return true
}

// ProcessCommand is the command line of a running process, to tell a job of ours from a new process that got
// the same number.
func ProcessCommand(pid int) string {
	if Linux {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(strings.ReplaceAll(toUTF8(data), "\x00", " "))
	}
	return strings.TrimSpace(Run(3*time.Second, "ps", "-p", fmt.Sprint(pid), "-o", "command=").Out)
}

// InterruptGroup is Ctrl+C for a job and everything it started (Metro, a dev server and its workers).
func InterruptGroup(pid int) { _ = syscall.Kill(-pid, syscall.SIGINT) }

// TerminateGroup ends a job's process group; force kills it.
func TerminateGroup(pid int, force bool) {
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}
	_ = syscall.Kill(-pid, signal)
}

func windowsMemory() *Mem { return nil }

// LowerPriority: elsewhere `nice` is put in front of the command.
func LowerPriority(cmd *exec.Cmd) {}
