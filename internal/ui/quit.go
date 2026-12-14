package ui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
)

// Quitting while work is still running.
//
// TwinPane never closes over a task without saying so. Every way out that can
// reach a running task — `Q` from the panels, `Ctrl+C` where it means quit
// (the viewer, properties, search, bulk rename, advanced search) — goes
// through requestQuit, which asks first when something is active and quits at
// once when nothing is:
//
//	Leave it running (l)   the job continues in its own worker process and
//	                       the next start reports how it ended; offered only
//	                       when every running task can outlive this process
//	Stop it and leave (s)  every task is asked to stop at its next safe
//	                       point, and TwinPane waits for them before leaving
//	Stay (Esc)             nothing happens and the work keeps running here
//
// A copy, move or delete can still raise a conflict or a low-space question,
// which needs this screen to be asked on, so it is never offered as something
// that can be left behind.

// maxQuitDialogTasks is how many running tasks the question lists before it
// counts the rest.
const maxQuitDialogTasks = 4

// activeTasks lists the tasks of this run that are still going, newest first.
func (a *App) activeTasks() []*opSession {
	var out []*opSession
	for _, s := range a.tasks.newest() {
		if s.active() {
			out = append(out, s)
		}
	}
	return out
}

// canOutlive reports whether every one of these tasks runs in a worker process
// and would keep going if this interface closed. Nothing running is not
// "leavable": there is nothing to leave.
func (a *App) canOutlive(tasks []*opSession) bool {
	if len(tasks) == 0 {
		return false
	}
	for _, s := range tasks {
		if a.detached[s.id] == nil {
			return false
		}
	}
	return true
}

// requestQuit is the one way out of TwinPane. With nothing running there is
// nothing to ask about and it quits at once; with something running the choice
// is made here, so no exit path can slip past the question.
func (a *App) requestQuit() tea.Cmd {
	if !a.busy() {
		return a.quitNow()
	}
	a.openQuitDialog()
	return nil
}

// openQuitDialog asks what to do with the work that is still running.
func (a *App) openQuitDialog() {
	// Asking again replaces any pending "stop and leave": the answer is only
	// acted on while this dialog is the one open.
	a.quitAfterStop = false
	d := &dialog{kind: dlgQuit}
	a.fillQuitDialog(d)
	a.dialog = d
}

// fillQuitDialog builds the question against the tasks that are running *now*.
// It is also used to refresh an open dialog: a task that finished meanwhile
// disappears from it, and the focus stays on the same button while that button
// still exists (never on one that became a different choice).
func (a *App) fillQuitDialog(d *dialog) {
	active := a.activeTasks()
	// The focus may only survive a refresh when the answers themselves did
	// not change: focus on "Stay" must never become focus on "Stop it and
	// leave" because a task finished in between.
	old := make([]string, len(d.buttons))
	for i, b := range d.buttons {
		old[i] = b.label
	}
	d.title = quitTitle(active)
	d.body = a.quitBody(active)
	d.buttons = a.quitButtons(active)
	unchanged := len(old) == len(d.buttons)
	if unchanged {
		for i, b := range d.buttons {
			if b.label != old[i] {
				unchanged = false
				break
			}
		}
	}
	switch {
	case unchanged && d.focus >= 0 && d.focus < len(d.buttons):
		// keep the button the user was on
	case len(active) == 0:
		d.focus = 0 // nothing runs: Enter does what Q asked
	case a.canOutlive(active):
		d.focus = 0 // leaving keeps the work going
	default:
		d.focus = len(d.buttons) - 1 // stay: never stop work by default
	}
	d.onEsc = func(a *App) tea.Cmd { return a.quitStay() }
	d.footer = quitFooter(active, a.canOutlive(active))
}

// refreshQuitDialog keeps an open question honest: the tasks listed in it are
// the ones still running, and an option that became impossible is gone.
func (a *App) refreshQuitDialog() {
	d := a.dialog
	if d == nil || d.kind != dlgQuit || a.quitting {
		return
	}
	a.fillQuitDialog(d)
}

func quitTitle(active []*opSession) string {
	if len(active) == 0 {
		return "Quit TwinPane?"
	}
	return fmt.Sprintf("Quit with %s still running?", plural(len(active), "task"))
}

func quitFooter(active []*opSession, leave bool) string {
	switch {
	case len(active) == 0:
		return "Enter quits · Esc stays"
	case leave:
		return "l leave it running · s stop it and leave · Esc stays"
	default:
		return "Enter selects · s stop it and leave · Esc stays"
	}
}

// quitBody explains the choice and names the work it is about.
func (a *App) quitBody(active []*opSession) []dline {
	if len(active) == 0 {
		return []dline{
			text("Nothing is running any more."),
			blank(),
			hint("TwinPane closes now; the panels, the task list and the history are back on the next start."),
		}
	}
	lines := []dline{text(plural(len(active), "task") + " still running:")}
	for i, s := range active {
		if i == maxQuitDialogTasks {
			lines = append(lines, text(fmt.Sprintf("  … and %d more", len(active)-maxQuitDialogTasks)))
			break
		}
		line := "  • " + s.title + " — " + taskStateWord(s)
		if s.prog.TotalBytes > 0 || s.prog.TotalItems > 0 {
			line += " · " + formatPercent(s.prog.Fraction())
		}
		lines = append(lines, text(line))
	}
	lines = append(lines, blank())
	if a.canOutlive(active) {
		lines = append(lines,
			text("Leave it running: a job continues in its own process and the next start reports how it ended."),
			text("Stop it and leave: every task stops at its next safe point, and nothing half-written is published."))
	} else {
		lines = append(lines,
			text("A copy, move or delete can still ask a question, so it cannot outlive TwinPane: it can only be stopped first."),
			text("Stop it and leave: every task stops at its next safe point — what it already did stays done."))
	}
	return append(lines, hint("Esc stays in TwinPane and the work keeps running."))
}

// quitButtons are the answers, in the order they are drawn. The first is the
// one Enter takes when the work can be left behind; where it cannot, the focus
// starts on Stay so Enter never stops work by accident.
func (a *App) quitButtons(active []*opSession) []button {
	leave := button{
		label: "Leave it running (l)", key: "l",
		run: func(a *App) tea.Cmd { return a.quitLeaveRunning() },
	}
	stop := button{
		label: "Stop it and leave (s)", key: "s",
		run: func(a *App) tea.Cmd { return a.quitStopAndLeave() },
	}
	stay := button{
		label: "Stay (Esc)",
		run:   func(a *App) tea.Cmd { return a.quitStay() },
	}
	switch {
	case len(active) == 0:
		return []button{
			{label: "Quit (Enter)", run: func(a *App) tea.Cmd { return a.quitNow() }},
			stay,
		}
	case a.canOutlive(active):
		return []button{leave, stop, stay}
	default:
		return []button{stop, stay}
	}
}

// quitNow closes TwinPane.
func (a *App) quitNow() tea.Cmd {
	a.dialog = nil
	a.quitting = true
	return tea.Quit
}

// quitLeaveRunning leaves every running task where it is. Only jobs that can
// outlive this process are offered here, so nothing is abandoned: their result
// is reported by the next start.
func (a *App) quitLeaveRunning() tea.Cmd {
	active := a.activeTasks()
	// The note has to be issued before quitting is set: notify drops messages
	// once it is, and this is the one thing the user must read.
	switch {
	case len(active) == 1:
		a.noteStatus(lvlInfo, capitalize(active[0].title)+" keeps running after TwinPane exits; its result is reported on the next start")
	case len(active) > 1:
		a.noteStatus(lvlInfo, plural(len(active), "task")+" keep running after TwinPane exits; their results are reported on the next start")
	}
	return a.quitNow()
}

// quitStopAndLeave asks every running task to stop at its next safe point and
// leaves once they have: a transfer keeps what it already copied, a compression
// publishes nothing until it is complete, and a job's worker removes its
// temporary file itself.
func (a *App) quitStopAndLeave() tea.Cmd {
	active := a.activeTasks()
	for _, s := range active {
		if !a.cancelTask(s.id) && s.active() && !s.canceling {
			// A prompt owns this task and this dialog cannot see it. Ask for
			// that answer instead of waiting for a stop nobody requested.
			a.noteStatus(lvlWarn, "Answer the task's question first, then quit again")
			return nil
		}
	}
	if len(active) == 0 {
		return a.quitNow()
	}
	a.dialog = nil
	a.quitAfterStop = true
	a.setStatusRow(fmt.Sprintf("Stopping %s before leaving…", plural(len(active), "task")), lvlWarn)
	return nil
}

// quitStay is Esc: nothing happens, and the work keeps running here.
func (a *App) quitStay() tea.Cmd {
	a.quitAfterStop = false
	a.dialog = nil
	return nil
}
