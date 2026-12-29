//go:build windows

package procutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"unsafe"
)

// CreateNoWindow is the CREATE_NO_WINDOW creation flag: no console window for the child.
const CreateNoWindow = 0x08000000

// Configure hides the child's window and keeps it from opening a console.
func Configure(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: CreateNoWindow}
}

// job ends the processes in it when its last handle closes, which Windows does when Rubban ends, however
// it ends. It stays 0 where it could not be made.
var job = sync.OnceValue(func() syscall.Handle {
	h, _, _ := kernel32.NewProc("CreateJobObjectW").Call(0, 0)
	if h == 0 {
		return 0
	}
	// What a child starts stays out of the job: a sign-in command may have opened the user's browser.
	const extendedLimitInformation, killOnJobClose, silentBreakaway = 9, 0x2000, 0x1000
	limits := jobExtendedLimits{LimitFlags: killOnJobClose | silentBreakaway}
	ok, _, _ := kernel32.NewProc("SetInformationJobObject").Call(h, extendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)) // #nosec G103 -- the struct the call reads
	if ok == 0 {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return 0
	}
	return syscall.Handle(h)
})

var kernel32 = syscall.NewLazyDLL("kernel32.dll")

// jobExtendedLimits is JOBOBJECT_EXTENDED_LIMIT_INFORMATION.
type jobExtendedLimits struct {
	PerProcessUserTimeLimit, PerJobUserTimeLimit int64
	LimitFlags                                   uint32
	MinimumWorkingSetSize, MaximumWorkingSetSize uintptr
	ActiveProcessLimit                           uint32
	Affinity                                     uintptr
	PriorityClass, SchedulingClass               uint32
	IOCounters                                   [6]uint64
	ProcessMemoryLimit, JobMemoryLimit           uintptr
	PeakProcessMemoryUsed, PeakJobMemoryUsed     uintptr
}

// EndWithUs makes a child end when this process does, also when it crashes or is killed. When that
// cannot be set up the child runs on, as it would without it.
func EndWithUs(p *os.Process) {
	h := job()
	if p == nil || h == 0 {
		return
	}
	const setQuota, terminate = 0x0100, 0x0001
	child, err := syscall.OpenProcess(setQuota|terminate, false, uint32(p.Pid)) // #nosec G115 -- a process number
	if err != nil {
		return
	}
	defer func() { _ = syscall.CloseHandle(child) }()
	_, _, _ = kernel32.NewProc("AssignProcessToJobObject").Call(uintptr(h), uintptr(child))
}

// Kill closes the whole process tree with taskkill, falling back to Process.Kill.
func Kill(p *os.Process) {
	if p == nil {
		return
	}
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	killer := exec.Command(filepath.Join(root, "System32", "taskkill.exe"), "/PID", strconv.Itoa(p.Pid), "/T", "/F")
	Configure(killer)
	if err := killer.Run(); err != nil {
		_ = p.Kill()
	}
}
