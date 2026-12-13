package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ThatOn3Gu7/TwinPane/internal/fsys"
	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
	"github.com/ThatOn3Gu7/TwinPane/internal/video"
)

// The video progress window follows the compression one step for step: the
// same geometry, the same bar, the same leave/cancel rules and the same
// summary. Only the labels differ, because a video job talks about the
// source's duration and the size it saved rather than about items.

const videoProgressInterval = 100 * time.Millisecond

// videoProgressState is one conversion job. Like the compression state it
// lives in a.videoJobs until dismissed, so the window can be left and
// re-opened (jobprogress.go). a.videoProgress is only the job on screen.
type videoProgressState struct {
	id            int
	req           video.Request
	version       string
	started       time.Time
	finishedAt    time.Time
	progress      ops.Progress
	result        video.Result
	frame         int
	cancelPending bool
	finished      bool
}

type opVideoDoneMsg struct {
	id  int
	res video.Result
}

type videoPulseMsg struct{ id int }

func (a *App) videoPulse(id int) tea.Cmd {
	return tea.Tick(videoProgressInterval, func(time.Time) tea.Msg { return videoPulseMsg{id: id} })
}

func (a *App) updateVideoDialog() {
	vp, d := a.videoProgress, a.dialog
	if vp == nil || d == nil || d.kind != dlgVideoProgress {
		return
	}
	verb := "Shrinking"
	if vp.req.Mode == video.Repackage {
		verb = "Repackaging"
	}
	if vp.finished {
		switch {
		case vp.result.Fatal != nil:
			d.title = verb + " failed"
		case vp.result.Canceled:
			d.title = verb + " canceled"
		case vp.result.CleanupErr != nil:
			d.title = verb + " complete, with a cleanup warning"
		default:
			d.title = verb + " complete"
		}
	} else {
		d.title = verb + " video"
	}
	d.width = 72
	d.body = []dline{
		text("Mode: " + video.ModeName(vp.req.Mode)),
		path("Destination: " + vp.req.Output),
		blank(),
	}
	if !vp.finished {
		status := "Preparing…"
		switch vp.progress.Phase {
		case "scanning":
			status = "Reading the source…"
		case "compressing":
			status = verb + "…"
		}
		d.body = append(d.body, text("Status: "+status), videoProgressBar(a, vp))
		if vp.cancelPending {
			d.body = append(d.body, warn("Cancellation requested — waiting for FFmpeg to stop and the temporary file to be removed."))
		} else {
			d.body = append(d.body, hint("You can leave this window: Esc keeps the conversion running in the background · c cancels safely."))
			if a.detachedEnabled() {
				// A conversion can outlive the interface, not only the window.
				d.body = append(d.body, hint("The conversion runs in its own process, so it also survives quitting TwinPane and reports its result on the next start."))
			}
		}
		// Two separate buttons, because they are two separate promises: Esc
		// leaves the job running, c stops it. One combined label used to make
		// them look like a single control.
		cancel := button{label: "Cancel (c)", key: "c", danger: true,
			run: func(a *App) tea.Cmd { return a.requestVideoCancel(vp.id) }}
		if vp.cancelPending {
			cancel = button{label: "Cancellation pending", key: "c", danger: true,
				run: func(a *App) tea.Cmd { return a.requestVideoCancel(vp.id) }}
		}
		d.buttons = []button{
			{label: "Leave it running (Esc)", run: func(a *App) tea.Cmd { return a.leaveJobWindow() }},
			cancel,
		}
		// Esc leaves, it does not stop: a conversion can take minutes and the
		// user must be able to close the window and come back later.
		d.onEsc = func(a *App) tea.Cmd { return a.leaveJobWindow() }
		d.footer = "Esc leave it running · c cancel · t task list"
		return
	}

	res := vp.result
	elapsed := vp.finishedAt.Sub(vp.started)
	if elapsed < 0 {
		elapsed = 0
	}
	state := "Completed"
	switch {
	case res.Fatal != nil:
		state = "Failed"
	case res.Canceled:
		state = "Canceled"
	case res.CleanupErr != nil:
		state = "Completed with warnings"
	}
	in := res.InSize()
	d.body = append(d.body,
		text("Status: "+state),
		text("Elapsed: "+elapsed.Round(100*time.Millisecond).String()),
	)
	if res.Mode == video.Repackage {
		d.body = append(d.body, text("Source: "+fsys.HumanSize(in)))
	} else {
		d.body = append(d.body, text("Source size: "+fsys.HumanSize(in)))
	}
	if res.Output != "" {
		out := res.Size()
		d.body = append(d.body, text("Result size: "+fsys.HumanSize(out)))
		if res.Mode != video.Repackage && in > 0 && out > 0 && out < in {
			d.body = append(d.body, text(fmt.Sprintf("Saved: %s (%d%% smaller)", fsys.HumanSize(in-out), 100-(out*100/in))))
		}
	}
	if res.ToolVersion != "" {
		d.body = append(d.body, hint("FFmpeg "+res.ToolVersion))
	}
	if res.Fatal != nil {
		d.body = append(d.body, blank(), warn("Error: "+res.Fatal.Error()))
	}
	if errs := res.Errors(); len(errs) > 0 {
		d.body = append(d.body, blank(), warn(fmt.Sprintf("%d file(s) could not be converted:", len(errs))))
		for _, item := range errs[:min(len(errs), 5)] {
			d.body = append(d.body, warn(item.Error()))
		}
	}
	if res.CleanupErr != nil {
		d.body = append(d.body, warn("Cleanup warning: "+res.CleanupErr.Error()))
	}
	if res.Canceled {
		d.body = append(d.body, blank(), warn("The destination was not published; any existing file was left unchanged."))
	} else if res.Output != "" {
		d.body = append(d.body, hint("The original file was not changed."))
	} else {
		d.body = append(d.body, hint("No temporary output remains; any existing destination was preserved."))
	}
	d.buttons = []button{{label: "Dismiss (Esc)", run: func(a *App) tea.Cmd { a.dismissJob(vp.id); return nil }}}
	d.onEsc = func(a *App) tea.Cmd { a.dismissJob(vp.id); return nil }
	d.footer = "Enter/Esc dismiss · ↑↓ / PgUp/PgDn scroll"
}

// videoProgressBar is the same bar the compression window draws, over the
// fraction of the source's duration already written.
func videoProgressBar(a *App, vp *videoProgressState) dline {
	p := vp.progress
	percent, reliable := compressionPercent(p)
	if vp.finished && vp.result.Output != "" {
		percent, reliable = 100, true
	}
	width := max(3, min(32, boxWidth(72, a.width)-18))
	var bar string
	if reliable {
		filled := int(float64(width) * percent / 100)
		if percent >= 100 {
			filled = width
		}
		bar = a.theme.ProgressFill.Render(strings.Repeat("█", filled)) +
			a.theme.ProgressEmpty.Render(strings.Repeat("░", width-filled))
		return dline{kind: lnRaw, text: "Progress: " + bar + fmt.Sprintf(" %3.0f%%", percent)}
	}
	cells := []rune(strings.Repeat("░", width))
	marker := min(4, width)
	start := vp.frame % max(1, width-marker+1)
	for i := 0; i < marker; i++ {
		cells[start+i] = '▓'
	}
	bar = a.theme.ProgressEmpty.Render(string(cells[:start])) +
		a.theme.ProgressFill.Render(string(cells[start:start+marker])) +
		a.theme.ProgressEmpty.Render(string(cells[start+marker:]))
	return dline{kind: lnRaw, text: "Progress: " + bar + " working"}
}

// requestVideoCancel stops the conversion. It is the c key of the window; Esc
// leaves instead (leaveJobWindow).
func (a *App) requestVideoCancel(id int) tea.Cmd {
	vp := a.videoProgress
	if vp == nil || vp.id != id {
		return nil
	}
	if vp.finished {
		return a.dismissJob(id)
	}
	if vp.cancelPending {
		return nil
	}
	if a.cancelTask(id) {
		vp.cancelPending = true
		a.updateVideoDialog()
	}
	return nil
}

func (a *App) dismissVideoDialog(id int) {
	a.dismissJob(id)
}
