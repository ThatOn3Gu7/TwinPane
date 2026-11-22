package pkgs

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ThatOn3Gu7/TwinPane/internal/fsys"
	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
	"github.com/ThatOn3Gu7/TwinPane/internal/proc"
)

// Package is one installed package.
type Package struct {
	Name    string
	Version string
	// Size is the installed size in bytes, 0 when the manager does not say.
	Size int64
}

// Installed lists the installed packages. It is one subprocess: a machine with
// a few thousand packages reads them in well under a second, and the screen
// keeps the list until the user reloads it.
func Installed(ctx context.Context, sys System) ([]Package, error) {
	if !sys.Available() {
		return nil, ErrNoManager
	}
	var argv []string
	switch sys.Manager {
	case DPKG:
		argv = []string{sys.Query, "-W", "-f=${Package}\t${Version}\t${Installed-Size}\n"}
	case Termux:
		argv = []string{sys.Query, "-W", "-f=${Package}\t${Version}\t${Installed-Size}\n"}
	case Pacman:
		argv = []string{sys.Tool, "-Q"}
	case RPM:
		argv = []string{sys.Query, "-qa", "--qf", "%{NAME}\t%{VERSION}-%{RELEASE}\t%{SIZE}\n"}
	case APK:
		argv = []string{sys.Tool, "info", "-v"}
	case MSI:
		// Windows keeps its installed programs in Settings → Apps, not in a
		// list msiexec can print: an empty list is the truth here, and the
		// screen says where to look.
		return nil, nil
	default:
		return nil, ErrNoManager
	}
	out, err := capture(ctx, sys, argv, 60*time.Second)
	if err != nil && out == "" {
		return nil, err
	}
	return parseInstalled(sys.Manager, out), nil
}

// parseInstalled reads each manager's listing.
func parseInstalled(m Manager, out string) []Package {
	var list []Package
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "warning") || strings.HasPrefix(line, "error") {
			continue
		}
		f := strings.Fields(line)
		var p Package
		switch m {
		case DPKG, Termux:
			// name<TAB>version<TAB>installed-size-in-KiB
			parts := strings.Split(line, "\t")
			if len(parts) < 2 {
				continue
			}
			p.Name, p.Version = parts[0], parts[1]
			if len(parts) > 2 {
				p.Size = parseKiB(parts[2])
			}
		case Pacman:
			// "name 1.2.3-1"
			if len(f) < 2 {
				continue
			}
			p.Name, p.Version = f[0], f[1]
		case RPM:
			parts := strings.Split(line, "\t")
			if len(parts) < 2 {
				continue
			}
			p.Name, p.Version = parts[0], parts[1]
			if len(parts) > 2 {
				p.Size = parseBytes(parts[2])
			}
		case APK:
			// "name-1.2.3-r0 description:" — version is the last dash-number
			if len(f) < 2 {
				continue
			}
			name, version := splitAlpineName(f[0])
			p.Name, p.Version = name, version
		}
		if p.Name != "" {
			list = append(list, p)
		}
	}
	return list
}

func parseKiB(s string) int64 {
	var n int64
	fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
	return n * 1024
}

func parseBytes(s string) int64 {
	var n int64
	fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
	return n
}

// splitAlpineName splits an apk package id into its name and version. The
// version is the last dash-separated field that starts with a digit and
// carries a "." or a "_r" (so "1.36.1-r5" is one field after "busybox"), and
// the name is everything before it.
func splitAlpineName(s string) (string, string) {
	parts := strings.Split(s, "-")
	for i := len(parts) - 1; i > 0; i-- {
		if looksLikeVersion(parts[i]) {
			// A version can itself contain dashes ("1.36.1-r5"): walk right
			// while the following fields continue it.
			end := i + 1
			for end < len(parts) && looksLikeVersionSuffix(parts[end]) {
				end++
			}
			return strings.Join(parts[:i], "-"), strings.Join(parts[i:end], "-")
		}
	}
	return s, ""
}

// looksLikeVersion reports whether a dash-separated field starts a version.
func looksLikeVersion(f string) bool {
	if f == "" || f[0] < '0' || f[0] > '9' {
		return false
	}
	return strings.ContainsAny(f, ".")
}

// looksLikeVersionSuffix reports whether f is a revision that belongs to the
// version before it ("r5", "r0").
func looksLikeVersionSuffix(f string) bool {
	if len(f) < 2 || f[0] != 'r' {
		return false
	}
	for _, r := range f[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Result is what running a plan produced.
type Result struct {
	Plan     Plan
	Output   string // what the programs printed (the task's output)
	Err      error  // the first failure
	Code     int    // the failing command's exit status
	Canceled bool
	Elapsed  time.Duration
	// Steps are the commands that ran, in order, with their outcome.
	Steps []Step
}

// Step is one command of a plan and what happened.
type Step struct {
	Command Command
	Code    int
	Err     error
}

// OK reports a plan that ran every command successfully.
func (r Result) OK() bool { return r.Err == nil && !r.Canceled }

// Summary is the one line the notification leads with.
func (r Result) Summary() string {
	switch {
	case r.Canceled:
		return "Package action cancelled — nothing else was run"
	case r.Err != nil:
		return "Package action failed: " + firstLine(r.Err.Error())
	case r.Plan.Action == Search:
		return "Search finished — the results are in the output"
	}
	return "Package action finished"
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// Run executes every command of a plan in order, stopping at the first
// failure. It reports through ops.Hooks: Progress for the step counter, and
// the output is returned as one string (the UI shows it in the task's output,
// and keeps the tail for the summary).
func Run(ctx context.Context, sys System, plan Plan, hooks ops.Hooks) (res Result) {
	start := time.Now()
	res = Result{Plan: plan}
	// Elapsed is a named result, so the defer records it on the value that is
	// actually returned (a plain `res` would have been copied already).
	defer func() { res.Elapsed = time.Since(start) }()
	if plan.Empty() {
		res.Err = errors.New("nothing to do: this system has no command for it")
		return res
	}
	total := int64(len(plan.Commands))
	for i, c := range plan.Commands {
		if ctx.Err() != nil {
			res.Canceled = true
			return res
		}
		argv := c.Argv
		if c.NeedsRoot && sys.Sudo != "" {
			argv = append([]string{sys.Sudo}, argv...)
		}
		if hooks.Progress != nil {
			hooks.Progress(ops.Progress{Phase: "packages", TotalItems: len(plan.Commands), DoneItems: i, Current: c.String(), TotalBytes: total, DoneBytes: int64(i), ByteOnly: true})
		}
		out, code, err := captureStream(ctx, sys, argv, hooks)
		// The transcript names each command, so a two-step plan reads like one.
		res.Output = joinOutput(res.Output, "$ "+strings.Join(argv, " ")+"\n"+out)
		res.Steps = append(res.Steps, Step{Command: c, Code: code, Err: err})
		if err != nil {
			res.Err, res.Code = err, code
			if ctx.Err() != nil {
				res.Canceled = true
			}
			return res
		}
		if ctx.Err() != nil {
			res.Canceled = true
			return res
		}
	}
	if hooks.Progress != nil {
		hooks.Progress(ops.Progress{Phase: "packages", TotalItems: len(plan.Commands), DoneItems: len(plan.Commands), TotalBytes: total, DoneBytes: total, ByteOnly: true})
	}
	return res
}

// joinOutput appends one command's output under a heading that names it, so a
// two-step plan reads like a transcript.
func joinOutput(prev, out string) string {
	if prev != "" && !strings.HasSuffix(prev, "\n") {
		prev += "\n"
	}
	return prev + out
}

// maxOutput is how much of a program's output is kept. A package manager can
// print megabytes; the task keeps the start (where the error usually is) and
// the end (where the summary is).
const maxOutput = 256 << 10

// captureStream runs one command and collects its combined output, calling
// hooks.Progress with the growing tail so the live view can show it.
func captureStream(ctx context.Context, sys System, argv []string, hooks ops.Hooks) (string, int, error) {
	if len(argv) == 0 {
		return "", 0, errors.New("empty command")
	}
	r, w, err := os.Pipe()
	if err != nil {
		return "", 0, err
	}
	child, err := proc.Start(proc.Spec{Path: argv[0], Args: argv, Env: sys.ChildEnv(), Files: []*os.File{nil, w, w}, Sys: proc.NewGroup()})
	w.Close()
	if err != nil {
		r.Close()
		return "", 0, fmt.Errorf("cannot start %s: %w", filepath.Base(argv[0]), err)
	}
	var mu sync.Mutex
	var buf strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		br := bufio.NewReaderSize(r, 32<<10)
		for {
			line, err := br.ReadString('\n')
			if line != "" {
				mu.Lock()
				buf.WriteString(line)
				mu.Unlock()
				if hooks.Progress != nil && len(line) > 1 {
					mu.Lock()
					tail := tailLines(buf.String(), 3)
					mu.Unlock()
					hooks.Progress(ops.Progress{Phase: "packages", Current: strings.TrimRight(tail, "\n"), ByteOnly: true})
				}
			}
			if err != nil {
				break
			}
		}
		r.Close()
	}()
	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			child.KillGroup()
		case <-stop:
		}
	}()
	st, werr := child.Wait()
	close(stop)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		// a helper inherited the pipe and keeps it open past the exit
		r.Close()
		<-done
	}
	mu.Lock()
	out := trimOutput(buf.String())
	mu.Unlock()
	code := st.Code
	switch {
	case ctx.Err() != nil:
		return out, code, ctx.Err()
	case werr != nil:
		return out, code, werr
	case !st.Success():
		msg := lastMeaningfulLine(out)
		if msg == "" {
			msg = st.String()
		}
		return out, code, fmt.Errorf("%s: %s", filepath.Base(argv[0]), msg)
	}
	return out, code, nil
}

// trimOutput keeps the first and last part of a very long output.
func trimOutput(s string) string {
	if len(s) <= maxOutput {
		return s
	}
	head := s[:maxOutput/4]
	tail := s[len(s)-3*maxOutput/4:]
	return head + "\n…\n" + tail
}

// tailLines is the last n lines of s (the live view's "Current:" line).
func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " ")
}

// lastMeaningfulLine is the manager's own error line, which is the one worth
// putting in the notification.
func lastMeaningfulLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l == "" || strings.HasPrefix(l, "(") && strings.HasSuffix(l, ")") {
			continue
		}
		return l
	}
	return ""
}

// capture runs a program and returns its combined output (the listing side:
// Installed and the small probes).
func capture(ctx context.Context, sys System, argv []string, timeout time.Duration) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("empty command")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, _, err := captureStream(ctx, sys, argv, ops.Hooks{})
	return out, err
}

// Out is a short helper for the UI: the last few lines of a result's output.
func (r Result) Tail(lines int) string {
	return tailLines(r.Output, lines)
}

// HumanSize is the shared size formatting, for the screen.
func HumanSize(n int64) string { return fsys.HumanSize(n) }

// ErrNotSupported is returned for an action the system cannot do (a search on
// a Windows box, for instance).
var ErrNotSupported = errors.New("this system's package manager does not support that")
