//go:build !windows

package jobs

import "syscall"

// detachedAttr puts the worker in a session of its own: it has no controlling
// terminal, so a ^C in the terminal, a hangup or the interface exiting cannot
// reach it, and it survives until it finishes on its own.
func detachedAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
