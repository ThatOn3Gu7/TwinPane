package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThatOn3Gu7/TwinPane/internal/compress"
	"github.com/ThatOn3Gu7/TwinPane/internal/history"
	"github.com/ThatOn3Gu7/TwinPane/internal/jobs"
	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
)

// The interface side of a job in a worker process: what the task list, the
// progress window, the notifications and the history do with a job whose work
// happens somewhere else (jobworker.go).
//
// The worker itself is a stand-in: these tests decide when a job reports and
// what it says, which is the point — the interface must behave the same
// whether the report comes from a process that is still busy or one that has
// just finished.

// workerStandIn stands in for the worker process. It keeps Launch's contract
// (a state file that exists the moment the job starts) and lets the test play
// the part of the worker writing its outcome.
type workerStandIn struct {
	t     *testing.T
	paths []string // state files of the jobs started, oldest first
}

func (w *workerStandIn) install(h *harness) {
	w.t.Helper()
	h.a.jobsLaunch = func(dir string, st *jobs.State) (string, error) {
		if st.ID == "" {
			st.ID = jobs.NewID(st.Started, 0)
		}
		path := jobs.Path(dir, st.ID)
		if err := jobs.Save(path, st); err != nil {
			return "", err
		}
		w.paths = append(w.paths, path)
		return path, nil
	}
}

// path is the state file of the job started last.
func (w *workerStandIn) path() string {
	w.t.Helper()
	if len(w.paths) == 0 {
		w.t.Fatal("no job was started")
	}
	return w.paths[len(w.paths)-1]
}

// report plays the part of the worker writing its outcome, exactly as
// jobs.RunState does when a job ends.
func (w *workerStandIn) report(mutate func(*jobs.State)) {
	w.t.Helper()
	path := w.path()
	st, err := jobs.Load(path)
	if err != nil {
		w.t.Fatalf("read the job's state: %v", err)
	}
	mutate(st)
	st.Done, st.Lost, st.PID = true, false, 0
	st.Updated, st.Phase = time.Now(), "finished"
	if err := jobs.Save(path, st); err != nil {
		w.t.Fatalf("write the outcome: %v", err)
	}
}

// running reports whether the job's state file says it is still going.
func (w *workerStandIn) running() bool {
	st, err := jobs.Load(w.path())
	return err == nil && !st.Done
}

// startDetachedCompress runs the ordinary compress flow (z, format, name,
// start) with jobs detached, and returns the stand-in worker.
func startDetachedCompress(t *testing.T, h *harness, env *opsEnv, watch bool) *workerStandIn {
	t.Helper()
	w := &workerStandIn{t: t}
	// Detached jobs need their folder; the stand-in takes the place of the
	// process that would run in it.
	h.a.jobsDir = t.TempDir()
	w.install(h)
	h.focus("a.txt")
	h.press("z")
	h.waitDialog(dlgCompress)
	h.chooseFormat("TAR")
	h.typeText("detached", false)
	h.press("enter")
	h.startJob(watch)
	return w
}

// A job in a worker process reports its result exactly like one that ran
// here: the window, the task list, the notification and the history record.
func TestDetachedCompressionReportsItsResult(t *testing.T) {
	h, env, _ := p4App(t, nil)
	w := startDetachedCompress(t, h, env, true)
	h.waitDialog(dlgCompressProgress)
	if !w.running() {
		t.Fatal("the job is not running in its state file")
	}
	s := h.a.tasks.latestActive()
	if s == nil || h.a.detached[s.id] == nil {
		t.Fatal("the running job is not registered as a worker job")
	}
	// The window says the work survives TwinPane, not only the window.
	if v := h.view(); !strings.Contains(v, "survives quitting TwinPane") {
		t.Fatalf("the window does not promise the job outlives TwinPane:\n%s", v)
	}

	out := filepath.Join(env.src, "detached.tar")
	w.report(func(st *jobs.State) {
		st.Outcome = &jobs.Outcome{
			Status:   "success",
			Summary:  "Created detached.tar (1 file, 4 B)",
			Output:   out,
			Files:    1,
			Bytes:    4,
			Size:     4,
			Finished: time.Now(),
		}
	})
	h.until("the job to finish", func() bool { return h.a.tasks.latestActive() == nil })

	// The window shows the finished summary like a local run would.
	if !h.dialogKind(dlgCompressProgress) {
		t.Fatalf("the progress window is gone: %v", h.a.dialog)
	}
	if v := h.view(); !strings.Contains(v, "compression complete") && !strings.Contains(v, "Final archive size") {
		t.Fatalf("the finished window lost its result:\n%s", v)
	}
	// The history records it as a normal, successful compression.
	rec := newestRecord(t, h)
	if rec.Status != history.StatusSuccess {
		t.Fatalf("history status = %v, want success (%+v)", rec.Status, rec)
	}
	if !strings.Contains(rec.Summary, "detached.tar") {
		t.Fatalf("history summary = %q", rec.Summary)
	}
	// The state file is gone: the job is finished, nothing to adopt later.
	entries, err := os.ReadDir(h.a.jobsDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("the jobs folder still holds %d entries (%v)", len(entries), err)
	}
}

// Quitting does not cancel a job in a worker process: the state file stays,
// nothing is recorded as interrupted, and the next start reports the result.
func TestQuittingLeavesADetachedJobRunning(t *testing.T) {
	h, env, _ := p4App(t, nil)
	w := startDetachedCompress(t, h, env, false)
	if h.a.dialog != nil {
		t.Fatalf("a background job opened a window: %v", h.a.dialog)
	}
	h.press("q")
	if h.quit {
		t.Fatal("Q closed over a running job without asking")
	}
	if !h.dialogKind(dlgQuit) {
		t.Fatalf("Q did not ask what to do with the job: %v", h.a.dialog)
	}
	// The three answers, and the safe one is the one Enter takes.
	v := h.view()
	for _, want := range []string{"Leave it running", "Stop it and leave", "Stay"} {
		if !strings.Contains(v, want) {
			t.Errorf("the quit question lacks %q:\n%s", want, v)
		}
	}
	if focus := h.a.dialog.buttons[h.a.dialog.focus].label; !strings.HasPrefix(focus, "Leave it running") {
		t.Fatalf("Enter should leave the job running, not %q", focus)
	}
	h.press("l") // Leave it running
	if !h.quit {
		t.Fatal("leaving the job running did not quit")
	}
	if !w.running() {
		t.Fatal("quitting cancelled or removed the job")
	}
	if rec := findRecord(h, "detached.tar"); rec != nil {
		t.Fatalf("the running job left a history record behind: %+v", rec)
	}
	// The message said what happens to it (it had to be issued before quitting
	// is set: notifications are dropped once it is).
	if got := noticeOrStatus(h); !strings.Contains(got, "keeps running") {
		t.Fatalf("nothing told the user the job keeps running: %q", got)
	}
}

// c in the task list asks the worker to stop; the task stays "stopping" until
// the worker's cancellation arrives, and is then reported as cancelled.
func TestCancelingADetachedJobAsksTheWorker(t *testing.T) {
	h, env, _ := p4App(t, nil)
	w := startDetachedCompress(t, h, env, false)
	path := w.path()

	h.press("t") // the task list
	if !h.a.tasks.showing {
		t.Fatal("t did not open the task list")
	}
	h.press("c")
	if !jobs.Canceled(path) {
		t.Fatal("cancelling did not ask the worker to stop")
	}
	if s := h.a.tasks.latestActive(); s == nil || !s.canceling {
		t.Fatalf("the task is not waiting for the worker to stop: %+v", h.a.tasks.latestActive())
	}
	// The worker's cancellation arrives and is reported like any other result.
	w.report(func(st *jobs.State) {
		st.Outcome = &jobs.Outcome{
			Status:   "canceled",
			Summary:  "Stopped before creating the archive",
			Canceled: true,
			Finished: time.Now(),
		}
	})
	h.until("the cancellation to be reported", func() bool { return h.a.tasks.latestActive() == nil })
	if rec := newestRecord(t, h); rec.Status != history.StatusCanceled {
		t.Fatalf("history status = %v, want canceled (%+v)", rec.Status, rec)
	}
	if fileExists(filepath.Join(env.src, "detached.tar")) {
		t.Fatal("a cancelled compression published its archive")
	}
	// The spent request is gone with the job.
	if jobs.Canceled(path) {
		t.Fatal("the cancel request outlived the job")
	}
}

// The jobs of an earlier session are adopted at start-up: a finished one is
// recorded and reported, a running one joins the task list with live progress
// and a working cancel, and one whose worker vanished is recorded as
// interrupted.
func TestAdoptsTheJobsOfAnEarlierSession(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	spec := func(id, src, dst string) jobs.Spec {
		return jobs.Spec{
			Kind: jobs.Compress, Title: "Creating TAR",
			Sources: []string{src}, Dest: dst,
			Compress: &compress.Request{Format: compress.TAR, Sources: []string{src}, Output: dst},
		}
	}
	finished := &jobs.State{
		ID: "job-finished", Spec: spec("job-finished", "/tmp/a.txt", "/tmp/a.tar"),
		Started: now.Add(-time.Hour), Updated: now.Add(-time.Hour), Done: true,
		Outcome: &jobs.Outcome{
			Status: "success", Summary: "Created a.tar (1 file, 4 B)",
			Output: "/tmp/a.tar", Files: 1, Bytes: 4, Size: 4,
			Finished: now.Add(-time.Hour),
		},
	}
	running := &jobs.State{
		ID: "job-running", Spec: spec("job-running", "/tmp/b.txt", "/tmp/b.tar"),
		Started:  now.Add(-2 * time.Minute),
		Updated:  now,
		Progress: ops.Progress{Phase: "compressing", DoneBytes: 37, TotalBytes: 100},
	}
	lost := &jobs.State{
		ID: "job-lost", Spec: spec("job-lost", "/tmp/c.txt", "/tmp/c.tar"),
		Started: now.Add(-20 * time.Minute), Updated: now.Add(-15 * time.Minute),
	}
	for _, st := range []*jobs.State{finished, running, lost} {
		if err := jobs.Save(jobs.Path(dir, st.ID), st); err != nil {
			t.Fatal(err)
		}
	}
	h, _ := newOpsAppConfigured(t, nil, nil, func(o *Options) { o.JobsDir = dir })

	// The finished one is recorded and reported, and its file is gone.
	rec := findRecord(h, "Created a.tar")
	if rec == nil || rec.Status != history.StatusSuccess {
		t.Fatalf("the finished job was not recorded as a success: %+v", rec)
	}
	if _, err := os.Stat(jobs.Path(dir, "job-finished")); !os.IsNotExist(err) {
		t.Fatal("the finished job's state file was not cleaned up")
	}
	// The one whose worker vanished is recorded as interrupted.
	if rec := findRecord(h, "interrupted"); rec == nil || rec.Status != history.StatusInterrupted {
		t.Fatalf("the lost job was not recorded as interrupted: %+v", rec)
	}
	// The running one is a task of this run, with live progress.
	if _, err := os.Stat(jobs.Path(dir, "job-running")); err != nil {
		t.Fatalf("the running job's state file is gone: %v", err)
	}
	s := h.a.tasks.latestActive()
	if s == nil {
		t.Fatal("the running job was not adopted into the task list")
	}
	d := h.a.detached[s.id]
	if d == nil || d.id != "job-running" {
		t.Fatalf("the adopted job is not registered as a worker job: %+v", d)
	}
	if got := s.prog.Fraction(); got != 0.37 {
		t.Fatalf("the adopted job lost its progress: %v", got)
	}
	if got := noticeOrStatus(h); !strings.Contains(got, "Adopted") {
		t.Fatalf("nothing reports the adoption: %q", got)
	}
	// It can be stopped from here, like a job started in this session.
	if !h.a.cancelDetached(s) {
		t.Fatal("cancelling the adopted job did not reach the worker")
	}
	if !jobs.Canceled(jobs.Path(dir, "job-running")) {
		t.Fatal("the cancel request was not written next to the adopted job")
	}
}

// A video conversion in a worker process reports its result through the same
// window, task list and history a local conversion would use (videoResultOf).
func TestDetachedVideoConversionReportsItsResult(t *testing.T) {
	h, env := slowVideoApp(t)
	w := &workerStandIn{t: t}
	h.a.jobsDir = t.TempDir()
	w.install(h)
	h.focus("one.mp4")
	startVideoJob(t, h, true)
	h.waitDialog(dlgVideoProgress)
	if !w.running() {
		t.Fatal("the conversion is not running in its state file")
	}
	out := filepath.Join(env.src, "one.small.mp4")
	w.report(func(st *jobs.State) {
		st.Outcome = &jobs.Outcome{
			Status:   "success",
			Summary:  "one.mp4 → one.small.mp4 (2.0x smaller)",
			Output:   out,
			Files:    1,
			Bytes:    4096,
			Size:     2048,
			Finished: time.Now(),
		}
	})
	h.until("the conversion to finish", func() bool { return h.a.tasks.latestActive() == nil })
	if !h.dialogKind(dlgVideoProgress) {
		t.Fatalf("the progress window is gone: %v", h.a.dialog)
	}
	if v := h.view(); !strings.Contains(v, "Shrinking complete") {
		t.Fatalf("the finished window lost its result:\n%s", v)
	}
	if rec := newestRecord(t, h); rec.Status != history.StatusSuccess {
		t.Fatalf("history status = %v, want success (%+v)", rec.Status, rec)
	}
	entries, err := os.ReadDir(h.a.jobsDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("the jobs folder still holds %d entries (%v)", len(entries), err)
	}
}

// When the worker cannot even be started, the job fails where it would have
// started: the window (if one is open) says so, the task ends, and nothing is
// left in the jobs folder for a later start to adopt.
func TestAJobThatCannotStartIsReported(t *testing.T) {
	h, env, _ := p4App(t, nil)
	h.a.jobsDir = t.TempDir()
	h.a.jobsLaunch = func(string, *jobs.State) (string, error) {
		return "", errors.New("no worker available")
	}
	h.focus("a.txt")
	h.press("z")
	h.waitDialog(dlgCompress)
	h.chooseFormat("TAR")
	h.typeText("cannot-start", false)
	h.press("enter")
	h.startJob(true)

	if s := h.a.tasks.latestActive(); s != nil {
		t.Fatalf("the task is still active after the launch failed: %+v", s)
	}
	if !h.dialogKind(dlgCompressProgress) {
		t.Fatalf("the progress window is not showing the failure: %v", h.a.dialog)
	}
	if v := h.view(); !strings.Contains(v, "failed") && !strings.Contains(v, "could not start") {
		t.Fatalf("the window does not explain the failure:\n%s", v)
	}
	entries, err := os.ReadDir(h.a.jobsDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("the jobs folder holds %d entries after a failed start (%v)", len(entries), err)
	}
	if rec := newestRecord(t, h); rec.Status != history.StatusFailed {
		t.Fatalf("history status = %v, want failed (%+v)", rec.Status, rec)
	}
	if fileExists(filepath.Join(env.src, "cannot-start.tar")) {
		t.Fatal("the failed job published an archive")
	}
}

// ---- helpers ---------------------------------------------------------------

// runRecords are this run's history records, newest first.
func runRecords(h *harness) []history.Record {
	if h.a.history == nil {
		return nil
	}
	cur := h.a.history.CurrentID()
	for _, sess := range h.a.history.Sessions() {
		if sess.ID == cur {
			return sess.Ops
		}
	}
	return nil
}

// newestRecord is the newest record of this run.
func newestRecord(t *testing.T, h *harness) history.Record {
	t.Helper()
	recs := runRecords(h)
	if len(recs) == 0 {
		t.Fatal("the history has no record for this run")
	}
	return recs[0]
}

// findRecord is the newest record whose summary or operation mentions s.
func findRecord(h *harness, s string) *history.Record {
	for _, r := range runRecords(h) {
		if strings.Contains(r.Summary, s) || strings.Contains(r.Op, s) {
			r := r
			return &r
		}
	}
	return nil
}

// noticeOrStatus is what the user would read: the pop-up, or the status row
// when there is no room for a pop-up.
func noticeOrStatus(h *harness) string {
	if n := h.a.notice; n != nil {
		return n.head + " " + n.msg + " " + strings.Join(n.body, " ")
	}
	st, _ := h.a.Status()
	return st
}
