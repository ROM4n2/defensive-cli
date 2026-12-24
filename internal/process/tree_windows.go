//go:build windows

package process

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	createSuspended                 = 0x00000004
	processTerminate                = 0x0001
	processSetQuota                 = 0x0100
	processSuspendResume            = 0x0800
	jobObjectExtendedLimitInfoClass = 9
	jobObjectLimitKillOnJobClose    = 0x2000
	waitObject0                     = 0x00000000
	waitTimeout                     = 0x00000102
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
	ntdll                        = syscall.NewLazyDLL("ntdll.dll")
	procNtResumeProcess          = ntdll.NewProc("NtResumeProcess")
)

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobObjectIoCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                jobObjectIoCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

func apiError(callErr error) error {
	if callErr != nil && !errors.Is(callErr, syscall.Errno(0)) {
		return callErr
	}
	return errors.New("windows api call failed")
}

func configureStart(cmd *exec.Cmd) {
	// Start suspended so the process is assigned to its Job Object before it can spawn
	// descendants; NtResumeProcess starts it only after the job ownership is established.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createSuspended}
}

func attachTree(cmd *exec.Cmd) (*treeController, error) {
	jobRaw, _, callErr := procCreateJobObjectW.Call(0, 0)
	if jobRaw == 0 {
		return nil, fmt.Errorf("create job object: %w", apiError(callErr))
	}
	job := syscall.Handle(jobRaw)
	info := jobObjectExtendedLimitInformation{}
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	setOK, _, setErr := procSetInformationJobObject.Call(
		uintptr(job),
		uintptr(jobObjectExtendedLimitInfoClass),
		uintptr(unsafe.Pointer(&info)),
		uintptr(unsafe.Sizeof(info)),
	)
	if setOK == 0 {
		syscall.CloseHandle(job)
		return nil, fmt.Errorf("configure job object: %w", apiError(setErr))
	}
	processHandle, openErr := syscall.OpenProcess(
		processTerminate|processSetQuota|processSuspendResume, false, uint32(cmd.Process.Pid),
	)
	if openErr != nil {
		syscall.CloseHandle(job)
		return nil, fmt.Errorf("open process for job assignment: %w", openErr)
	}
	assignOK, _, assignErr := procAssignProcessToJobObject.Call(uintptr(job), uintptr(processHandle))
	if assignOK == 0 {
		syscall.CloseHandle(processHandle)
		syscall.CloseHandle(job)
		return nil, fmt.Errorf("assign process to job object: %w", apiError(assignErr))
	}
	status, _, _ := procNtResumeProcess.Call(uintptr(processHandle))
	if int32(status) < 0 {
		terminated, _, _ := procTerminateJobObject.Call(uintptr(job), 1)
		_ = terminated
		syscall.CloseHandle(processHandle)
		_, _ = syscall.WaitForSingleObject(job, 500)
		syscall.CloseHandle(job)
		return nil, fmt.Errorf("resume process: NTSTATUS 0x%x", uint32(status))
	}
	syscall.CloseHandle(processHandle)
	return &treeController{job: job}, nil
}

type treeController struct {
	job syscall.Handle
}

func (t *treeController) terminate() {
	if t == nil || t.job == 0 {
		return
	}
	event, _ := syscall.WaitForSingleObject(t.job, 0)
	if event == waitObject0 {
		return
	}
	ok, _, _ := procTerminateJobObject.Call(uintptr(t.job), 1)
	_ = ok
}

func (t *treeController) waitGone(ctx context.Context) error {
	if t == nil || t.job == 0 {
		return nil
	}
	for {
		event, waitErr := syscall.WaitForSingleObject(t.job, 20)
		if waitErr == nil && event == waitObject0 {
			return nil
		}
		if waitErr != nil {
			return fmt.Errorf("wait job object: %w", waitErr)
		}
		if event != waitTimeout && event != waitObject0 {
			return fmt.Errorf("wait job object returned 0x%x", event)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("job object still active: %w", ctx.Err())
		default:
		}
	}
}

func (t *treeController) close() {
	if t == nil || t.job == 0 {
		return
	}
	_ = syscall.CloseHandle(t.job)
	t.job = 0
}
