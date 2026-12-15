package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ThatOn3Gu7/TwinPane/internal/jobs"
)

// Quitting with work still running asks first (quit.go): leave the job where
// it is, stop it and then leave, or stay. Nothing closes over a task.

// Esc is "stay": the question closes, the job keeps running, and asking again
// asks again.
func TestQuitStaysWhenTheUserSaysStay(t *testing.T) {
	h, env, _ := p4App(t, nil)
	w := startDetachedCompress(t, h, env, false)

	h.press("q")
	if !h.dialogKind(dlgQuit) {
		t.Fatalf("Q did not ask what to do with the job: %v", h.a.dialog)
	}
	h.press("esc")
	if h.a.dialog != nil {
		t.Fatal("Esc did not close the question")
	}
	if h.quit {
		t.Fatal("Esc quit TwinPane")
	}
	if !w.running() {
		t.Fatal("Esc stopped the job")
	}
	if s := h.a.tasks.latestActive(); s == nil || !s.active() {
		t.Fatal("Esc lost the task")
	}
	// Asking again asks again — the choice is never remembered for the user.
	h.press("q")
	if !h.dialogKind(dlgQuit) {
		t.Fatalf("the second Q did not ask: %v", h.a.dialog)
	}
	h.press("esc")
}

// "Stop it and leave" asks the worker to stop, waits for it to actually stop,
// and only then leaves — with the cancellation reported like any other result.
func TestQuitStopsTheJobThenLeaves(t *testing.T) {
	h, env, _ := p4App(t, nil)
	w := startDetachedCompress(t, h, env, false)
	path := w.path()

	h.press("q")
	h.press("s") // stop it and leave
	if h.a.dialog != nil {
		t.Fatalf("the question did not close: %v", h.a.dialog)
	}
	if h.quit {
		t.Fatal("TwinPane left before the job stopped")
	}
	if !jobs.Canceled(path) {
		t.Fatal("the job was not asked to stop")
	}
	if s := h.a.tasks.latestActive(); s == nil || !s.canceling {
		t.Fatalf("the task is not stopping: %+v", h.a.tasks.latestActive())
	}
	if got := h.status(); !strings.Contains(got, "Stopping") {
		t.Fatalf("the status row does not say it is stopping: %q", got)
	}
	// The worker reports the cancellation; only then does TwinPane leave.
	w.report(func(st *jobs.State) {
		st.Outcome = &jobs.Outcome{Status: "canceled", Canceled: true,
			Summary: "Stopped before creating the archive"}
	})
	h.until("TwinPane to leave", func() bool { return h.quit })
	if s := h.a.tasks.latestActive(); s != nil {
		t.Fatalf("left with a task still running: %+v", s)
	}
}

// A task that cannot outlive TwinPane (a copy, a delete) is never offered as
// something that can be left behind: the question only offers stopping it —
// and Escape, which is where the focus starts, so Enter never stops work.
func TestQuitWithAnInProcessTaskOffersOnlyStopping(t *testing.T) {
	h, _ := newOpsApp(t, nil, nil)
	stopped := false
	s := &opSession{id: 701, title: "Copying", state: taskRunning,
		cancel: func() { stopped = true },
		events: make(chan tea.Msg, 1),
		from:   []string{"/src/a.txt"},
		to:     "/dst",
	}
	h.a.tasks.add(s)

	h.press("q")
	if !h.dialogKind(dlgQuit) {
		t.Fatalf("Q did not ask: %v", h.a.dialog)
	}
	if strings.Contains(h.view(), "Leave it running") {
		t.Fatalf("a copy was offered as leavable:\n%s", h.view())
	}
	body := dialogBody(h.a.dialog)
	for _, want := range []string{"Stop it and leave (s)", "Stay (Esc)", "can only be stopped first"} {
		if !strings.Contains(body, want) {
			t.Errorf("the question lacks %q:\n%s", want, body)
		}
	}
	if focus := h.a.dialog.buttons[h.a.dialog.focus].label; !strings.HasPrefix(focus, "Stay") {
		t.Fatalf("Enter should stay, not %q", focus)
	}
	h.press("esc")
	if h.quit || stopped {
		t.Fatal("Esc quit or stopped the copy")
	}

	// Now choose to stop it and leave: the copy is cancelled first, and
	// TwinPane waits for it instead of abandoning it.
	h.press("q")
	h.press("s")
	if !stopped || s.state != taskCanceling {
		t.Fatalf("the copy was not asked to stop (stopped=%v state=%v)", stopped, s.state)
	}
	if h.quit {
		t.Fatal("TwinPane left before the copy stopped")
	}
	h.a.finishTask(s, taskCanceled, "Copy cancelled")
	h.press("j") // any message runs the "everything stopped, so leave" check
	if !h.quit {
		t.Fatal("TwinPane did not leave after the copy stopped")
	}
}

// Ctrl+C is the interrupt key first, everywhere: with work running it stops
// the latest task — visibly, in the task row — and never exits over it. Only
// once nothing runs does it leave, which is also the only time there is
// nothing to ask about.
func TestCtrlCInterruptsWorkInsteadOfQuitting(t *testing.T) {
	h, env, _ := p4App(t, nil)
	w := startDetachedCompress(t, h, env, false)
	h.press("v") // read-only preview of the selected file
	if h.a.viewer == nil {
		t.Fatal("the viewer did not open")
	}
	h.press("ctrl+c")
	if h.quit {
		t.Fatal("Ctrl+C left while the job was running")
	}
	if h.dialogKind(dlgQuit) {
		t.Fatal("Ctrl+C interrupted the job; it did not try to exit")
	}
	if !jobs.Canceled(w.path()) {
		t.Fatal("Ctrl+C did not interrupt the job")
	}
	w.report(func(st *jobs.State) {
		st.Outcome = &jobs.Outcome{Status: "canceled", Canceled: true,
			Summary: "Stopped before creating the archive"}
	})
	h.until("the job to stop", func() bool { return h.a.tasks.latestActive() == nil })

	// With nothing running, Ctrl+C from the same overlay leaves without a
	// question: there is no work to warn about.
	h.press("esc") // close the viewer
	h.press("ctrl+c")
	if !h.quit {
		t.Fatal("Ctrl+C did not leave with nothing running")
	}
}

// The question follows the tasks: one that finished while it was open is no
// longer listed, and once nothing runs Enter does what Q asked.
func TestQuitQuestionFollowsTheTasks(t *testing.T) {
	h, _ := newOpsApp(t, nil, nil)
	s := &opSession{id: 702, title: "Copying", state: taskRunning,
		cancel: func() {}, events: make(chan tea.Msg, 1),
		from: []string{"/src/a.txt"}, to: "/dst",
	}
	h.a.tasks.add(s)

	h.press("q")
	if !h.dialogKind(dlgQuit) {
		t.Fatalf("Q did not ask: %v", h.a.dialog)
	}
	if body := dialogBody(h.a.dialog); !strings.Contains(body, "Copying") {
		t.Fatalf("the running task is not named:\n%s", body)
	}
	h.a.finishTask(s, taskCompleted, "Copied 1 file")
	h.a.Update(key("j")) // any message refreshes the open question
	if !h.dialogKind(dlgQuit) {
		t.Fatalf("the question closed by itself: %v", h.a.dialog)
	}
	if body := dialogBody(h.a.dialog); !strings.Contains(body, "Nothing is running any more") {
		t.Fatalf("the finished task is still listed:\n%s", body)
	}
	if focus := h.a.dialog.buttons[h.a.dialog.focus].label; !strings.HasPrefix(focus, "Quit") {
		t.Fatalf("Enter should now quit, not %q", focus)
	}
	h.press("enter")
	if !h.quit {
		t.Fatal("Enter did not quit once nothing was running")
	}
}

// dialogBody is the question as it is written, without the line breaks the
// renderer wraps it into — a phrase must not depend on how wide the terminal
// happens to be.
func dialogBody(d *dialog) string {
	if d == nil {
		return ""
	}
	out := ""
	for _, l := range d.body {
		out += l.text + "\n"
	}
	for _, b := range d.buttons {
		out += b.label + "\n"
	}
	return out
}

// With nothing running there is nothing to ask: Q quits at once (the same is
// covered for ^C by TestQuit in app_test.go).
func TestQuitWithoutWorkDoesNotAsk(t *testing.T) {
	h, _, _ := p4App(t, nil)
	h.press("q")
	if h.a.dialog != nil {
		t.Fatalf("Q asked with nothing running: %v", h.a.dialog)
	}
	if !h.quit {
		t.Fatal("Q did not quit")
	}
}
