package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ThatOn3Gu7/TwinPane/internal/compress"
	"github.com/ThatOn3Gu7/TwinPane/internal/history"
	"github.com/ThatOn3Gu7/TwinPane/internal/jobs"
	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
	"github.com/ThatOn3Gu7/TwinPane/internal/video"
)

// Long jobs in a process of their own (see internal/jobs).
//
// A compression or a video conversion can take many minutes, and it used to be
// a goroutine of the interface: it ended when the interface did. Those two now
// run in a detached worker process, so
//
//   - quitting (Q, ^C, a closed terminal, a crash) leaves the job running;
//   - the worker keeps a small state file current, and that file is what the
//     progress window, the task list, the status row and the history read;
//   - the next start adopts every state file it finds: a finished job becomes a
//     recorded, reported task, a running one a task with a live bar and a
//     working cancel, and one that stopped updating is reported as interrupted
//     instead of staying "running" forever.
//
// Everything visible — the window, its buttons, its summary, the task list row,
// the notification — is unchanged. What changed is where the work happens and
// that the interface polls a file instead of waiting on a channel.

// pollInterval is how often the interface reads the state files of the jobs it
// follows. The worker writes at most every jobs.ProgressInterval, so this is
// the bar's resolution and cheap enough to keep the animation smooth.
const pollInterval = 200 * time.Millisecond

// detachedJob is the interface's side of one worker process.
type detachedJob struct {
	path string // the worker's state file
	id   string // the job's own identifier
	// canceling records that a stop was requested, so the window can say it is
	// waiting for the safe stopping point.
	canceling bool
}

// jobPollMsg asks the interface to read the state files again.
type jobPollMsg struct{}

// detachedEnabled reports whether long jobs run in a worker process. An
// embedder (or a test) that passes no jobs folder keeps them in this process,
// where they always were.
func (a *App) detachedEnabled() bool { return a.jobsDir != "" }

// jobPolling reports whether a followed job is still running.
func (a *App) jobPolling() bool {
	for id := range a.detached {
		if s := a.tasks.get(id); s != nil && s.active() {
			return true
		}
	}
	return false
}

// pollJobs schedules the next read of the state files. One tick is pending at a
// time, and none once nothing runs, so an idle TwinPane does no work for this.
func (a *App) pollJobs(cmd tea.Cmd) tea.Cmd {
	if a.pollScheduled || !a.detachedEnabled() || !a.jobPolling() {
		return cmd
	}
	a.pollScheduled = true
	return tea.Batch(cmd, tea.Tick(pollInterval, func(time.Time) tea.Msg { return jobPollMsg{} }))
}

// handleJobPoll reads every followed job's state file, updates its progress and
// hands finished jobs to the normal finishing code, which is what makes a
// worker's result look exactly like one the interface produced itself.
func (a *App) handleJobPoll() tea.Cmd {
	a.pollScheduled = false
	var cmds []tea.Cmd
	for _, id := range a.detachedIDs() {
		d := a.detached[id]
		s := a.tasks.get(id)
		if d == nil || s == nil || !s.active() {
			continue
		}
		st, err := jobs.Load(d.path)
		if err != nil {
			if os.IsNotExist(err) {
				// The worker's file is gone and it never reported: say so
				// rather than wait for a file that will not come back.
				cmds = append(cmds, a.finishDetachedMissing(s))
			}
			continue // a single unreadable read is retried on the next tick
		}
		if cmd := a.applyDetachedProgress(s, st, d); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

// detachedIDs lists the followed task ids in task order (map order would make
// the order of several finished jobs arbitrary).
func (a *App) detachedIDs() []int {
	ids := make([]int, 0, len(a.detached))
	for id := range a.detached {
		ids = append(ids, id)
	}
	for i := 1; i < len(ids); i++ {
		for j := i; j > 0 && ids[j] < ids[j-1]; j-- {
			ids[j], ids[j-1] = ids[j-1], ids[j]
		}
	}
	return ids
}

// applyDetachedProgress copies a state's progress into the task (and into the
// job state its window draws) and finishes the task once the outcome is there.
func (a *App) applyDetachedProgress(s *opSession, st *jobs.State, d *detachedJob) tea.Cmd {
	s.prog = st.Progress
	if cp, ok := a.compressJobs[s.id]; ok && !cp.finished {
		cp.progress = st.Progress
		a.updateCompressionDialog()
	}
	if vp, ok := a.videoJobs[s.id]; ok && !vp.finished {
		vp.progress = st.Progress
		a.updateVideoDialog()
	}
	switch {
	case st.Done && st.Outcome != nil:
		return a.finishDetached(s, st.Outcome)
	case st.Lost:
		return a.finishDetachedLost(s)
	case !st.Live(a.now(), jobs.StaleAfter):
		// The state file stopped changing: the worker was killed before it
		// could report. Record that, once.
		st.Lost, st.Done = true, true
		if st.Readable() {
			_ = jobs.Save(d.path, st)
		}
		return a.finishDetachedLost(s)
	}
	return nil
}

// finishDetached turns a worker's outcome into the same result the in-process
// engine would have produced and goes through the same finishing code, so the
// window, the summary, the task list row, the notification and the history
// record are unchanged.
func (a *App) finishDetached(s *opSession, out *jobs.Outcome) tea.Cmd {
	var cmd tea.Cmd
	switch s.detachedKind {
	case jobs.Compress:
		cmd = a.finishZip(s, compressResultOf(out))
	case jobs.Video:
		cmd = a.finishVideo(s, videoResultOf(out, s.from))
	default:
		cmd = a.finishDetachedLost(s)
	}
	if d := a.detached[s.id]; d != nil {
		jobs.Remove(d.path)
		delete(a.detached, s.id)
	}
	return cmd
}

// failJobState marks a job's window finished with a reason, so a lost or
// unreported job cannot keep a spinner running.
func (a *App) failJobState(s *opSession, reason error) {
	if cp, ok := a.compressJobs[s.id]; ok && cp != nil && !cp.finished {
		cp.finished, cp.finishedAt = true, a.now()
		cp.result = compress.Result{Fatal: reason}
		a.updateCompressionDialog()
	}
	if vp, ok := a.videoJobs[s.id]; ok && vp != nil && !vp.finished {
		vp.finished, vp.finishedAt = true, a.now()
		vp.result = video.Result{Fatal: reason}
		a.updateVideoDialog()
	}
}

// finishDetachedLost reports a job whose worker stopped without an outcome.
func (a *App) finishDetachedLost(s *opSession) tea.Cmd {
	if s == nil || !s.active() {
		return nil
	}
	reason := fmt.Errorf("the background worker stopped before reporting")
	summary := capitalize(s.title) + " was interrupted — its outcome is unknown"
	details := []string{
		"the background worker stopped before reporting (killed, power loss or a crash)",
		"finished files are in place; a half-written temporary file was never published",
	}
	a.failJobState(s, reason)
	a.taskResult(s, lvlWarn, "Background job interrupted", summary, detailsBody(details)...)
	a.setStatusRow("", lvlInfo)
	a.finishTask(s, taskFailed, summary, details...)
	if d := a.detached[s.id]; d != nil {
		jobs.Remove(d.path)
		delete(a.detached, s.id)
	}
	return nil
}

// finishDetachedMissing reports a job whose state file disappeared: the worker
// could not write its outcome (a full disk, a removed folder), so the result is
// genuinely unknown — saying that is better than a spinner that never stops.
func (a *App) finishDetachedMissing(s *opSession) tea.Cmd {
	if s == nil || !s.active() {
		return nil
	}
	reason := fmt.Errorf("the background worker's state file disappeared")
	summary := capitalize(s.title) + " finished — the worker could not report its result"
	a.failJobState(s, reason)
	a.taskResult(s, lvlWarn, "Background job finished", summary,
		"the result may be there; the worker could not record it")
	a.finishTask(s, taskPartial, summary,
		"the background worker's state file disappeared before it reported its outcome")
	delete(a.detached, s.id)
	return nil
}

// ---- starting -------------------------------------------------------------

// startDetached launches a job in a worker process and registers it as a task
// of this session, exactly where the in-process engine used to start. It
// reports false when the worker could not be started, in which case the task
// has already been failed and reported.
func (a *App) startDetached(s *opSession, spec jobs.Spec, watch bool) bool {
	if s == nil || !a.detachedEnabled() {
		return false
	}
	st := &jobs.State{
		ID:      jobs.NewID(s.started, s.id),
		Spec:    spec,
		Started: s.started,
		Updated: s.started,
	}
	path, err := a.jobsLaunch(a.jobsDir, st)
	if err != nil {
		summary := capitalize(s.title) + " could not start"
		a.taskResult(s, lvlErr, "Background job failed", summary, errText(err))
		// A window opened for this job must not keep spinning on work that
		// never started: it shows the failure instead, like any failed job.
		a.failJobState(s, err)
		a.finishTask(s, taskFailed, summary, errText(err))
		return false
	}
	if a.detached == nil {
		a.detached = map[int]*detachedJob{}
	}
	s.detachedKind = spec.Kind
	a.detached[s.id] = &detachedJob{path: path, id: st.ID}
	a.pollScheduled = false // the poller may have stopped while nothing ran
	if !watch {
		// A watched job's window is already open and the first poll fills its
		// bar; a background one announces itself instead.
		a.notifyBackground(s)
	}
	return true
}

// cancelDetached asks a worker to stop and keeps the task "canceling" until its
// outcome arrives, exactly like cancelling an in-process job.
func (a *App) cancelDetached(s *opSession) bool {
	if s == nil {
		return false
	}
	d := a.detached[s.id]
	if d == nil {
		return false
	}
	if d.canceling {
		return true
	}
	if err := jobs.Cancel(d.path); err != nil {
		a.noteStatus(lvlErr, "could not ask the background job to stop: "+errText(err))
		return false
	}
	d.canceling = true
	a.markJobCanceling(s.id, true)
	a.updateCompressionDialog()
	a.updateVideoDialog()
	return true
}

// releaseDetachedJobs is what makes "leave while a job runs" honest: at quit
// time every worker keeps running, so its history record is handed over to the
// next start (which reports the real outcome) instead of being left behind as a
// bogus "interrupted" one. It also says on the log what is still going.
func (a *App) releaseDetachedJobs() int {
	n := 0
	for _, id := range a.detachedIDs() {
		s := a.tasks.get(id)
		if s == nil || !s.active() {
			continue
		}
		n++
		if a.history != nil && s.hist.id != "" {
			a.history.Drop(s.hist.id)
		}
		a.logStatus(fmt.Sprintf("left running in the background: %s", capitalize(s.title)), lvlInfo)
	}
	if n > 0 {
		a.logStatus(fmt.Sprintf("%s will report the result on the next start", plural(n, "background job")), lvlInfo)
	}
	return n
}

// ---- adopting an earlier run ----------------------------------------------

// adoptJobs finishes the record of the jobs of earlier runs: a finished one is
// recorded and reported with a notification, a running one is adopted into the
// task list (live bar, working cancel), and one whose worker vanished is
// recorded as interrupted. It runs at start-up, before the first frame.
func (a *App) adoptJobs() tea.Cmd {
	if !a.detachedEnabled() {
		return nil
	}
	files, bad := jobs.LoadDir(a.jobsDir)
	now := a.now()
	var cmds []tea.Cmd
	live, finished := 0, 0
	for _, f := range files {
		st := f.State
		switch {
		case st.Done && st.Outcome != nil:
			a.adoptFinished(f.Path, st)
			finished++
		case st.Live(now, jobs.StaleAfter):
			cmds = append(cmds, a.adoptRunning(f.Path, st))
			live++
		default:
			a.adoptLost(f.Path, st)
			finished++
		}
	}
	if len(bad) > 0 {
		a.logRecovery("recovery.jobs", "jobs: "+errText(bad[0]))
	}
	jobs.Prune(a.jobsDir, now)
	switch {
	case live > 0:
		a.noteStatus(lvlInfo, fmt.Sprintf("Adopted %s from an earlier session — still running",
			plural(live, "background job")))
	case finished > 0:
		a.noteStatus(lvlInfo, "Background work from an earlier session finished — the result is in the task list (t)")
	}
	return tea.Batch(cmds...)
}

// adoptFinished records a job that completed while TwinPane was not running.
func (a *App) adoptFinished(path string, st *jobs.State) {
	out := *st.Outcome
	status := history.StatusSuccess
	switch out.Status {
	case "canceled":
		status = history.StatusCanceled
	case "partial":
		status = history.StatusPartial
	case "failed":
		status = history.StatusFailed
	}
	summary := strings.TrimSpace(out.Summary)
	if summary == "" {
		summary = capitalize(st.Title()) + " finished"
	}
	if st.Lost {
		status = history.StatusInterrupted
		summary = capitalize(st.Title()) + " was interrupted — its outcome is unknown"
	}
	rec := history.Record{
		Op:       opTitle(st.Title()),
		Status:   status,
		Started:  st.Started,
		Finished: out.Finished,
		Sources:  append([]string(nil), st.Spec.Sources...),
		Dest:     st.Spec.Dest,
		Items:    sourceNames(st.Spec.Sources),
		Summary:  summary,
		Details:  out.DetailLines(),
		Files:    out.Files,
		Dirs:     out.Dirs,
		Links:    out.Links,
		Bytes:    out.Bytes,
	}
	if out.Output != "" {
		rec.Result = "wrote " + out.Output
	}
	rec.Errors = append([]string(nil), out.Errors...)
	if out.Fatal != "" {
		rec.Errors = append(rec.Errors, out.Fatal)
	}
	if out.Cleanup != "" {
		rec.Errors = append(rec.Errors, "temporary output cleanup: "+out.Cleanup)
	}
	if a.history != nil && !st.Started.IsZero() {
		a.history.Add(rec)
	}
	level := lvlErr
	switch {
	case st.Lost:
		level = lvlWarn
	case out.Status == "success":
		level = lvlOK
	case out.Status == "canceled" || out.Status == "partial":
		level = lvlWarn
	}
	head := capitalize(st.Title()) + " finished while TwinPane was not running"
	if st.Lost {
		head = capitalize(st.Title()) + " was interrupted"
	}
	body := []string{}
	if out.Output != "" {
		body = append(body, "→ "+out.Summary)
	}
	body = append(body, detailsBody(out.DetailLines())...)
	a.result(level, head, summary, body...)
	if st.Readable() {
		jobs.Remove(path)
	}
}

// adoptRunning adds a job of an earlier session to this run's task list, so it
// can be watched and stopped like one started here.
func (a *App) adoptRunning(path string, st *jobs.State) tea.Cmd {
	s, _ := a.newSession(st.Title(), 0, st.Spec.Sources)
	// The context newSession made belongs to an operation that is not running
	// here: the worker holds the job, and stopping it is a request to the
	// worker (cancelDetached).
	s.cancel()
	s.cancel, s.to, s.started = nil, st.Spec.Dest, st.Started
	s.adopted, s.detachedKind = true, st.Spec.Kind
	s.prog = st.Progress
	a.historyTouch(s)
	// The record was begun when this run noticed the job; its work started
	// with the earlier one.
	if a.history != nil && s.hist.id != "" {
		a.history.Update(s.hist.id, history.Update{Started: st.Started})
	}
	if a.detached == nil {
		a.detached = map[int]*detachedJob{}
	}
	a.detached[s.id] = &detachedJob{path: path, id: st.ID}
	a.ensureJobMaps()
	switch st.Spec.Kind {
	case jobs.Compress:
		cp := &compressProgressState{id: s.id, started: st.Started, progress: st.Progress}
		if st.Spec.Compress != nil {
			cp.req = *st.Spec.Compress
			cp.format, _ = compress.Lookup(cp.req.Format)
		}
		a.compressJobs[s.id] = cp
	case jobs.Video:
		vp := &videoProgressState{id: s.id, started: st.Started, progress: st.Progress}
		if st.Spec.Video != nil {
			vp.req = *st.Spec.Video
			vp.version = st.Spec.Video.Version
		}
		a.videoJobs[s.id] = vp
	}
	// The way back is the task list, exactly as for a job of this session.
	a.notify(noticeInfo, capitalize(st.Title())+" is still running from an earlier session", noticeTaskHint)
	if a.notice != nil {
		a.notice.task = s.id
	}
	return nil
}

// adoptLost records a job whose worker stopped without reporting.
func (a *App) adoptLost(path string, st *jobs.State) {
	now := a.now()
	summary := capitalize(st.Title()) + " was interrupted — its outcome is unknown"
	details := []string{
		"the background worker stopped before reporting (killed, power loss or a crash)",
		"finished files are in place; a half-written temporary file was never published",
	}
	if a.history != nil {
		a.history.Add(history.Record{
			Op:       opTitle(st.Title()),
			Status:   history.StatusInterrupted,
			Started:  st.Started,
			Finished: now,
			Sources:  append([]string(nil), st.Spec.Sources...),
			Dest:     st.Spec.Dest,
			Items:    sourceNames(st.Spec.Sources),
			Summary:  summary,
			Details:  details,
		})
	}
	a.result(lvlWarn, capitalize(st.Title())+" was interrupted", summary, detailsBody(details)...)
	if st.Readable() {
		jobs.Remove(path)
	}
}

// ---- worker outcomes back to the engine shapes -----------------------------

// compressResultOf rebuilds a compress.Result from a worker's outcome, so the
// window and the task list treat it exactly like a local run.
func compressResultOf(out *jobs.Outcome) compress.Result {
	res := compress.Result{
		Output:   out.Output,
		Files:    out.Files,
		Dirs:     out.Dirs,
		Links:    out.Links,
		Bytes:    out.Bytes,
		Size:     out.Size,
		Excluded: append([]string(nil), out.Excluded...),
		Canceled: out.Canceled,
	}
	if out.Fatal != "" {
		res.Fatal = fmt.Errorf("%s", out.Fatal)
	}
	for _, e := range out.Errors {
		res.Errors = append(res.Errors, ops.ItemError{Op: "compress", Err: fmt.Errorf("%s", e)})
	}
	if out.Cleanup != "" {
		res.CleanupErr = fmt.Errorf("%s", out.Cleanup)
	}
	return res
}

// videoResultOf rebuilds a video.Result from a worker's outcome. The source is
// the task's first source, which is what the engine reports for it.
func videoResultOf(out *jobs.Outcome, sources []string) video.Result {
	src := ""
	if len(sources) > 0 {
		src = sources[0]
	}
	res := video.Result{Output: out.Output, Canceled: out.Canceled}
	if out.Fatal != "" {
		res.Fatal = fmt.Errorf("%s", out.Fatal)
	}
	if out.Output != "" {
		res.Files = []video.FileResult{{Source: src, Output: out.Output, InSize: out.Bytes, Size: out.Size}}
	}
	for _, e := range out.Errors {
		res.Files = append(res.Files, video.FileResult{Source: src, Err: fmt.Errorf("%s", e)})
	}
	if out.Cleanup != "" {
		res.CleanupErr = fmt.Errorf("%s", out.Cleanup)
	}
	return res
}

// specForCompress is the worker description of a compression.
func specForCompress(title string, req compress.Request) jobs.Spec {
	return jobs.Spec{
		Kind:     jobs.Compress,
		Title:    title,
		Sources:  append([]string(nil), req.Sources...),
		Dest:     req.Output,
		Compress: &req,
	}
}

// specForVideo is the worker description of a video conversion.
func specForVideo(title string, req video.Request) jobs.Spec {
	return jobs.Spec{
		Kind:    jobs.Video,
		Title:   title,
		Sources: append([]string(nil), req.Sources...),
		Dest:    req.Output,
		Video:   &req,
	}
}

// jobsFolderHint describes where a running job's state file lives, for help
// text and diagnostics ("" when jobs are not detached).
func (a *App) jobsFolderHint() string {
	if a.jobsDir == "" {
		return ""
	}
	return filepath.Join(a.jobsDir, "*"+jobs.Suffix)
}
