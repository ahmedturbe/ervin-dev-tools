//go:build windows

package plat

import (
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	createNoWindow        = 0x08000000
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
)

// HideWindow keeps a console window from flashing up for every command.
func HideWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

// GroupAttrs starts a job in its own process group, without a window.
func GroupAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow | createNewProcessGroup}
}

func detachAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup}
}

// detachLine starts a ready command line as it is (cmd's `start` needs its own quoting).
func detachLine(line, dir string) bool {
	cmd := exec.Command("cmd")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line, CreationFlags: detachedProcess | createNewProcessGroup}
	if err := cmd.Start(); err != nil {
		return false
	}
	go cmd.Wait() //nolint:errcheck
	return true
}

func fileID(path string) string {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	handle, err := syscall.CreateFile(name, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(handle)
	var info syscall.ByHandleFileInformation
	if syscall.GetFileInformationByHandle(handle, &info) != nil || (info.FileIndexHigh == 0 && info.FileIndexLow == 0) {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
}

// ProcessAlive says whether a process runs.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := syscall.OpenProcess(0x1000, false, uint32(pid)) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(handle)
	var code uint32
	if syscall.GetExitCodeProcess(handle, &code) != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

// ProcessCommand is the command line of a running process.
func ProcessCommand(pid int) string {
	return strings.TrimSpace(Run(8*time.Second, "powershell", "-NoProfile", "-Command",
		fmt.Sprintf("(Get-CimInstance Win32_Process -Filter 'ProcessId=%d').CommandLine", pid)).Out)
}

// InterruptGroup: Windows has no Ctrl+C for a process without a console, so a stop starts with TerminateGroup.
func InterruptGroup(pid int) {}

// TerminateGroup ends a job and everything it started.
func TerminateGroup(pid int, force bool) {
	argv := []string{"taskkill", "/PID", fmt.Sprint(pid), "/T"}
	if force {
		argv = append(argv, "/F")
	}
	Run(10*time.Second, argv...)
}

type memoryStatus struct {
	Length, Load                                             uint32
	Total, Available, PageTotal, PageAvailable, VirtualTotal uint64
	VirtualAvailable, Extended                               uint64
}

func windowsMemory() *Mem {
	status := memoryStatus{}
	status.Length = uint32(unsafe.Sizeof(status))
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	if ok, _, _ := proc.Call(uintptr(unsafe.Pointer(&status))); ok == 0 {
		return nil
	}
	mb := func(v uint64) int64 { return int64(v / 1048576) }
	committed := int64(status.PageTotal-status.PageAvailable) - int64(status.Total-status.Available)
	swapTotal := int64(status.PageTotal) - int64(status.Total)
	return &Mem{Total: mb(status.Total), Available: mb(status.Available),
		SwapUsed: max(0, committed/1048576), SwapTotal: max(0, swapTotal/1048576)}
}

// LowerPriority starts a job below normal priority (GroupAttrs first).
func LowerPriority(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= 0x00004000 // BELOW_NORMAL_PRIORITY_CLASS
}
