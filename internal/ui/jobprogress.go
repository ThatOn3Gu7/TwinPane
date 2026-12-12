package ui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Long jobs: archive compression and video conversion.
//
// Both can take minutes on a single file, so both ask how they should run
// before anything starts:
//
//	Watch its progress (Enter)   the progress window opens over the panels
//	Run in the background (b)    only the status line and the task list
//
// The progress window is never a trap. Esc (or q) leaves it and the job keeps
// running, with a notification saying so; ⏎ in the task list opens the window
// again. Only Esc *inside* the window leaves; the same Esc that used to cancel
// is now c, which is the one key that stops work. That is the contract the live
// window of a large copy already has (live.go), so the two behave the same.
//
// Several jobs can run at once (one per marked video, or a conversion started
// while an archive is being written). Their state lives in a.jobs, keyed by
// task id, so hiding a window or opening the task list never loses it:
// a.compressProgress and a.videoProgress are only *the job whose window is
// open*, which is exactly what they always meant.

// jobKey identifies one job's state and the window that shows it.
type jobKey struct {
	kind dialogKind // dlgCompressProgress or dlgVideoProgress
	id   int        // the task's id
}

// jobSummary is the part of a job's presentation the two windows share.
type jobSummary interface {
	verb() string                           // "Compressing", "Converting video"
	windowTitle() string                    // the dialog's title while it runs
	summaryLines(a *App, width int) []dline // the finished report
	finishedResult() bool                   // true once the result is in
}

// ---- the start question ---------------------------------------------------------

// jobStartDialog asks how a job should run. start is called with the answer.
// Unlike a large copy it is asked for every job: one video or one folder is
// enough to take minutes.
func (a *App) jobStartDialog(what, detail string, start func(a *App, watch bool) tea.Cmd) tea.Cmd {
	d := &dialog{kind: dlgJobStart, title: what + " — watch it or leave it running?"}
	d.body = []dline{
		text(detail),
		blank(),
		text("Watching opens a progress window over the panels; Esc leaves it and the job keeps running."),
		text("Running in the background shows the progress in the status line and in the task list (t)."),
		blank(),
		hint("Either way the sources are untouched and the result is published only when it is complete."),
	}
	d.buttons = []button{
		{label: "Watch its progress (Enter)", run: func(a *App) tea.Cmd {
			a.dialog = nil
			return start(a, true)
		}},
		{label: "Run in the background (b)", key: "b", run: func(a *App) tea.Cmd {
			a.dialog = nil
			return start(a, false)
		}},
	}
	// Esc cannot lose the work: like the large-copy prompt it takes the
	// watching default.
	d.onEsc = d.buttons[0].run
	d.footer = "Enter or Esc watch the progress · b runs it in the background"
	a.dialog = d
	return nil
}

// jobWindowKey returns the job shown by the progress window, if one is open.
func (a *App) jobWindowKey() (jobKey, bool) {
	d := a.dialog
	if d == nil {
		return jobKey{}, false
	}
	switch d.kind {
	case dlgCompressProgress:
		if cp := a.compressProgress; cp != nil {
			return jobKey{dlgCompressProgress, cp.id}, true
		}
	case dlgVideoProgress:
		if vp := a.videoProgress; vp != nil {
			return jobKey{dlgVideoProgress, vp.id}, true
		}
	}
	return jobKey{}, false
}

// leaveJobWindow closes the progress window without stopping anything. A job
// that is still running says so in a notification and keeps its row in the
// task list; a finished one just drops its summary (the notification and the
// task list keep it).
func (a *App) leaveJobWindow() tea.Cmd {
	if cp := a.compressProgress; cp != nil {
		a.compressProgress = nil
		a.closeJobWindow()
		if s := a.tasks.get(cp.id); s != nil && s.active() {
			a.notifyBackground(s)
		}
		return nil
	}
	if vp := a.videoProgress; vp != nil {
		a.videoProgress = nil
		a.closeJobWindow()
		if s := a.tasks.get(vp.id); s != nil && s.active() {
			a.notifyBackground(s)
		}
		return nil
	}
	return nil
}

// closeJobWindow clears the dialog only when it is a progress window, so it
// can never take an unrelated dialog with it.
func (a *App) closeJobWindow() {
	if d := a.dialog; d != nil && d.kind.progressWindow() {
		a.dialog = nil
	}
}

// progressWindow reports whether kind is a long job's progress window.
func (k dialogKind) progressWindow() bool {
	return k == dlgCompressProgress || k == dlgVideoProgress
}

// ensureJobMaps makes the two job maps usable. newSession does it for real
// sessions; this keeps a test (or an embedder building an App by hand) from
// having to.
func (a *App) ensureJobMaps() {
	if a.compressJobs == nil {
		a.compressJobs = map[int]*compressProgressState{}
	}
	if a.videoJobs == nil {
		a.videoJobs = map[int]*videoProgressState{}
	}
}

// registerJob records a job by task id.
func (a *App) registerJob(id int, cp *compressProgressState, vp *videoProgressState) {
	a.ensureJobMaps()
	if cp != nil {
		a.compressJobs[id] = cp
	}
	if vp != nil {
		a.videoJobs[id] = vp
	}
}

// showJob is the way back from the task list: it opens the window of a job
// that is still running (or still holding its finished summary).
func (a *App) showJob(id int) tea.Cmd {
	if cp, ok := a.compressJobs[id]; ok {
		a.compressProgress = cp
		a.dialog = &dialog{kind: dlgCompressProgress, width: 72}
		a.updateCompressionDialog()
		if !cp.finished {
			return a.compressPulse(id)
		}
		return nil
	}
	if vp, ok := a.videoJobs[id]; ok {
		a.videoProgress = vp
		a.dialog = &dialog{kind: dlgVideoProgress, width: 72}
		a.updateVideoDialog()
		if !vp.finished {
			return a.videoPulse(id)
		}
		return nil
	}
	return nil
}

// jobForTask reports whether a task is a long job with a window, and its state.
func (a *App) jobForTask(id int) (jobKey, bool) {
	if _, ok := a.compressJobs[id]; ok {
		return jobKey{dlgCompressProgress, id}, true
	}
	if _, ok := a.videoJobs[id]; ok {
		return jobKey{dlgVideoProgress, id}, true
	}
	return jobKey{}, false
}

// dismissJob forgets a finished job: its window closes and its state goes, so
// the task list row is what remains (and the notification before that).
func (a *App) dismissJob(id int) tea.Cmd {
	if cp, ok := a.compressJobs[id]; ok && cp.finished {
		delete(a.compressJobs, id)
		if a.compressProgress != nil && a.compressProgress.id == id {
			a.compressProgress = nil
			a.closeJobWindow()
		}
	}
	if vp, ok := a.videoJobs[id]; ok && vp.finished {
		delete(a.videoJobs, id)
		if a.videoProgress != nil && a.videoProgress.id == id {
			a.videoProgress = nil
			a.closeJobWindow()
		}
	}
	return nil
}

// jobCancelPending records a requested stop so the window can say it is
// waiting for the job to stop safely. The job itself is cancelled by
// cancelTask (c in the window, or the task list).
func (a *App) markJobCanceling(id int, pending bool) {
	if cp, ok := a.compressJobs[id]; ok {
		cp.cancelPending = pending
	}
	if vp, ok := a.videoJobs[id]; ok {
		vp.cancelPending = pending
	}
}

// jobStartedAt is when the task behind a job began, for the elapsed line.
func jobStartedAt(s *opSession) time.Time {
	if s == nil {
		return time.Time{}
	}
	return s.started
}

// jobWindowFinished reports whether the job whose window is open has a result
// (so its keys dismiss rather than leave).
func (a *App) jobWindowFinished() bool {
	if cp := a.compressProgress; cp != nil {
		return cp.finished
	}
	if vp := a.videoProgress; vp != nil {
		return vp.finished
	}
	return false
}
