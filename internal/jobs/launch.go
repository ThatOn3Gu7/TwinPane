package jobs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ThatOn3Gu7/TwinPane/internal/proc"
)

// executable resolves the program to start. It is a variable so a test can
// point it at a worker stub while everything else stays the real thing.
var executable = os.Executable

// Launch starts a detached worker for spec and returns the state file it will
// keep current.
//
// The worker is a second TwinPane process (`twinpane --run-job STATE`), not a
// goroutine: it has its own session (so a ^C in the terminal, a closed
// terminal or the interface exiting never reaches it), no terminal attached
// (stdin, stdout and stderr are the null device, so it can never confuse the
// screen) and no parent to wait for it.
//
// The state file is written *before* the process starts, so a start that fails
// or an interface that dies in between still leaves a record of the job that
// the next start can report as interrupted.
func Launch(dir string, st *State) (string, error) {
	if st == nil {
		return "", errors.New("no job to start")
	}
	if err := st.Spec.Valid(); err != nil {
		return "", err
	}
	exe, err := executable()
	if err != nil {
		return "", fmt.Errorf("find the TwinPane program: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if st.ID == "" {
		st.ID = NewID(time.Now(), 0)
	}
	if st.Version == 0 {
		st.Version = formatVersion
	}
	if st.Started.IsZero() {
		st.Started = time.Now()
	}
	st.PID, st.Done, st.Outcome, st.Lost = 0, false, nil, false
	st.Updated = st.Started
	path := Path(dir, st.ID)
	// A leftover state file from an id collision would be adopted as this job:
	// start from a clean file, cancel request included.
	Remove(path)
	if err := Save(path, st); err != nil {
		return "", err
	}

	// Started through proc (never os/exec): the same seccomp-safe path every
	// other child of TwinPane takes, with no terminal attached (the nil files
	// become /dev/null) and its own session.
	child, err := proc.Start(proc.Spec{
		Path:  exe,
		Args:  []string{exe, RunJobFlag, path},
		Dir:   filepath.Dir(path), // its own folder, not wherever the interface started
		Env:   workerEnv(),
		Files: []*os.File{nil, nil, nil},
		Sys:   detachedAttr(),
	})
	if err != nil {
		// Nothing will run: leave a finished state so the job is reported as
		// failed instead of staying "running" until it goes stale.
		now := time.Now()
		st.Done = true
		st.Updated = now
		st.Outcome = &Outcome{
			Status:   "failed",
			Summary:  "could not start the background worker: " + err.Error(),
			Fatal:    err.Error(),
			Finished: now,
		}
		_ = Save(path, st)
		return path, fmt.Errorf("start the background worker: %w", err)
	}
	// The worker is its own process; this one can go away freely.
	go func() { _, _ = child.Wait() }()
	return path, nil
}

// RunJobFlag is the flag that makes TwinPane a worker instead of a browser.
// It is a command-line flag rather than an environment variable so the process
// is self-describing in a process list (`ps` shows what it is doing).
const RunJobFlag = "--run-job"

// workerEnv is the environment the worker inherits. The terminal identification
// variables are dropped: the worker has no terminal, and a program that
// believed otherwise could try to talk to it.
func workerEnv() []string {
	drop := map[string]bool{"TERM": true, "TERMINFO": true, "COLORTERM": true, "TMUX": true, "TMUX_PANE": true}
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name := kv
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				name = kv[:i]
				break
			}
		}
		if drop[name] {
			continue
		}
		out = append(out, kv)
	}
	return out
}
