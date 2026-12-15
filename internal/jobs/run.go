package jobs

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/ThatOn3Gu7/TwinPane/internal/compress"
	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
	"github.com/ThatOn3Gu7/TwinPane/internal/video"
)

// The two engines the worker runs, as variables so a test can put a fake one
// in place of the real thing without touching the state, cancel and outcome
// code around them (which is what this package owns).
var (
	videoRun       = video.Run
	compressCreate = compress.Create
)

// RunState executes the job described by the state file at path and keeps the
// file current until the job ends. It is what `twinpane --run-job` calls: the
// process has no terminal, no screen and nobody to ask, so it runs with the
// safe defaults the interface would use when it cannot ask either:
//
//   - a destination that already exists is skipped, never overwritten
//     (Overwrite is only ever set by an explicit answer in the interface);
//   - a low-space condition aborts the job instead of filling the disk.
//
// A cancel request (see Cancel) stops the job at the next safe point, exactly
// like ^C in the interface: the engine removes its temporary file and the
// outcome says the job was canceled.
//
// The error return is about the state file, not the job: a read or write
// failure means the interface cannot follow the job, so the worker exits
// rather than run work nobody can report on.
func RunState(path string) error {
	st, err := Load(path)
	if err != nil {
		return err
	}
	if err := st.Spec.Valid(); err != nil {
		return err
	}
	now := time.Now()
	if st.Started.IsZero() {
		st.Started = now
	}
	st.Version = formatVersion
	st.PID = os.Getpid()
	st.Done, st.Outcome, st.Lost = false, nil, false
	st.Updated = now
	if err := Save(path, st); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watchCancel(ctx, cancel, path)

	hooks := ops.Hooks{Progress: progressWriter(path, st)}

	var out Outcome
	switch st.Spec.Kind {
	case Video:
		res := videoRun(ctx, *st.Spec.Video, hooks)
		out = videoOutcome(res)
	case Compress:
		res := compressCreate(ctx, *st.Spec.Compress, hooks)
		out = compressOutcome(res)
	default:
		// Spec.Valid already refused this; keeping the branch explicit means
		// a future kind cannot be run by an old binary by accident.
		return fmt.Errorf("unknown job kind %q", st.Spec.Kind)
	}
	finish(path, st, out)
	return nil
}

// watchCancel cancels ctx as soon as a cancel request appears next to the
// state file. The check is a cheap stat in the worker's own process, so it
// works on every platform and does not depend on the PID still being the one
// the interface remembers.
func watchCancel(ctx context.Context, cancel context.CancelFunc, statePath string) {
	go func() {
		// A request made between the launch and the first tick counts too: the
		// user may have pressed c before the worker had even started.
		if Canceled(statePath) {
			cancel()
			return
		}
		t := time.NewTicker(CancelPollInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if Canceled(statePath) {
					cancel()
					return
				}
			}
		}
	}()
}

// progressWriter returns the hook that keeps the state file's progress current,
// throttled to ProgressInterval so a fast engine cannot turn progress into a
// disk-bound job.
func progressWriter(path string, st *State) func(ops.Progress) {
	var last time.Time
	return func(p ops.Progress) {
		now := time.Now()
		if !last.IsZero() && now.Sub(last) < ProgressInterval {
			return
		}
		last = now
		st.Progress = p
		st.Phase = p.Phase
		st.Updated = now
		_ = Save(path, st) // a failed progress write is not worth stopping for
	}
}

// finish records the outcome and the last progress, so the interface can draw
// the finished bar from what the engine really did. The cancel request is
// consumed here: a job that ended has no further use for it, and a leftover
// request would cancel a later job that reused the file.
func finish(path string, st *State, out Outcome) {
	out.Finished = time.Now()
	st.Done = true
	st.Outcome = &out
	st.Updated = out.Finished
	st.Phase = "finished"
	st.PID = 0
	if err := Save(path, st); err != nil {
		fmt.Fprintf(os.Stderr, "twinpane: %v\n", err)
	}
	if cancelPath, err := cancelRequestPath(path); err == nil {
		_ = os.Remove(cancelPath) // the job is over: its request is spent
	}
}

// videoOutcome flattens a video result into the neutral shape.
func videoOutcome(res video.Result) Outcome {
	out := Outcome{
		Output:   res.Output,
		Summary:  res.Summary(),
		Canceled: res.Canceled,
		Files:    res.Done(),
		Bytes:    res.InSize(),
		Size:     res.Size(),
		Status:   "success",
	}
	if res.Fatal != nil {
		out.Fatal = res.Fatal.Error()
	}
	for _, e := range res.Errors() {
		out.Errors = append(out.Errors, e.Error())
	}
	if res.CleanupErr != nil {
		out.Cleanup = res.CleanupErr.Error()
	}
	out.Status = outcomeStatus(out, res.Created())
	return out
}

// compressOutcome flattens a compression result into the neutral shape.
func compressOutcome(res compress.Result) Outcome {
	out := Outcome{
		Output:   res.Output,
		Summary:  res.Summary(),
		Canceled: res.Canceled,
		Files:    res.Files,
		Dirs:     res.Dirs,
		Links:    res.Links,
		Bytes:    res.Bytes,
		Size:     res.Size,
		Excluded: append([]string(nil), res.Excluded...),
		Status:   "success",
	}
	if res.Fatal != nil {
		out.Fatal = res.Fatal.Error()
	}
	for _, e := range res.Errors {
		out.Errors = append(out.Errors, e.Error())
	}
	if res.CleanupErr != nil {
		out.Cleanup = res.CleanupErr.Error()
	}
	out.Status = outcomeStatus(out, res.Created())
	return out
}

// outcomeStatus is the same ladder the interface uses for its own tasks, so a
// detached job's record reads exactly like an attached one.
func outcomeStatus(o Outcome, created bool) string {
	partial := created || o.Files+o.Dirs+o.Links > 0
	switch {
	case o.Canceled:
		if partial || len(o.Errors) > 0 {
			return "partial"
		}
		return "canceled"
	case o.Fatal != "" || len(o.Errors) > 0 || o.Cleanup != "":
		if partial {
			return "partial"
		}
		return "failed"
	}
	return "success"
}

// DetailLines are the extra explanation lines the task list shows for an
// outcome: the failure, the item errors, the cleanup problem and the items a
// compression left out.
func (o Outcome) DetailLines() []string {
	var out []string
	if o.Fatal != "" {
		out = append(out, "Stopped: "+o.Fatal)
	}
	for _, e := range o.Errors {
		out = append(out, "Failed: "+e)
	}
	if o.Cleanup != "" {
		out = append(out, "Temporary output cleanup: "+o.Cleanup)
	}
	for _, e := range o.Excluded {
		out = append(out, "Not included: "+e)
	}
	return out
}

// Level is how the interface should report the outcome: "ok", "warn" or
// "err" (the names of the interface's levels, kept as strings so this package
// stays independent of it).
func (o Outcome) Level() string {
	switch {
	case o.OK():
		return "ok"
	case o.Canceled:
		return "warn"
	case o.Created():
		return "warn"
	}
	return "err"
}

// ErrText renders an outcome's failure for a one-line message ("" when fine).
func (o Outcome) ErrText() string {
	switch {
	case o.Fatal != "":
		return o.Fatal
	case len(o.Errors) > 0:
		return o.Errors[0]
	case o.Cleanup != "":
		return o.Cleanup
	}
	return ""
}
