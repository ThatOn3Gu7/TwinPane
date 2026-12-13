//go:build windows

package jobs

import "syscall"

// detachedAttr keeps the worker alive when the interface's console goes away:
// no console is inherited and none is created (the worker has no use for one),
// and it gets its own process group so a ^C in the console is not delivered to
// it.
func detachedAttr() *syscall.SysProcAttr {
	const (
		createNewProcessGroup = 0x00000200
		detachedProcess       = 0x00000008
	)
	return &syscall.SysProcAttr{CreationFlags: createNewProcessGroup | detachedProcess}
}
