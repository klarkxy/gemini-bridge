//go:build windows

package bridge

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// jobObject wraps a Windows Job Object configured with KILL_ON_JOB_CLOSE so a
// cancelled CLI takes its whole process tree down.
type jobObject struct {
	mu       sync.Mutex
	h        windows.Handle
	assigned bool
}

func newJobObject() *jobObject {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(h)
		return nil
	}
	return &jobObject{h: h}
}

func (j *jobObject) assign(pid uint32) bool {
	if j == nil {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(j.h, h); err != nil {
		return false
	}
	j.mu.Lock()
	j.assigned = true
	j.mu.Unlock()
	return true
}

func (j *jobObject) terminate(code uint32) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.h != 0 {
		_ = windows.TerminateJobObject(j.h, code)
	}
}

func (j *jobObject) Close() {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.h != 0 {
		_ = windows.CloseHandle(j.h)
		j.h = 0
	}
}
