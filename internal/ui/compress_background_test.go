package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An archive that takes long enough to leave: a few MiB of incompressible data
// so XZ works for a second or two, even under -race.
func busyFolder(t *testing.T, h *harness, env *opsEnv) {
	t.Helper()
	dir := filepath.Join(env.src, "busy")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1<<20)
	seed := uint32(11)
	for i := range buf {
		seed = seed*1664525 + 1013904223
		buf[i] = byte(seed >> 24)
	}
	for i := 0; i < 3; i++ {
		if err := os.WriteFile(filepath.Join(dir, "f"+string(rune('A'+i))), buf, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h.exec(h.a.panels[0].Refresh())
	h.settle()
}

// A running compression can be left: the window closes, the archive keeps
// being written, and the task list is the way back. Esc never cancels.
func TestCompressionWindowCanBeLeftRunning(t *testing.T) {
	h, env, _ := p4App(t, nil)
	busyFolder(t, h, env)
	h.focus("busy")
	h.press("z")
	h.waitDialog(dlgCompress)
	h.chooseFormat("TAR.XZ")
	h.typeText("left-running", false)
	h.press("enter")
	h.startJob(true)
	h.waitDialog(dlgCompressProgress)
	out := filepath.Join(env.src, "left-running.tar.xz")
	if !fileExists(out) {
		// fine: the job is still running, which is the point
	}
	h.press("esc")
	if h.a.dialog != nil {
		t.Fatalf("Esc must leave the window, not stay on it:\n%s", h.view())
	}
	if n := h.a.notice; n == nil || !strings.Contains(n.head+" "+n.msg, "background") {
		t.Fatalf("leaving did not report the job: %+v", h.a.notice)
	}
	// It keeps going and finishes with a real archive.
	h.untilWithin("archive written", 60*time.Second, func() bool { return fileExists(out) })
	h.idle()
	if h.a.compressProgress != nil {
		t.Fatal("the window came back by itself")
	}

	// The way back: the task list opens the same window, summary included.
	h.press("t")
	h.press("enter")
	if !h.dialogKind(dlgCompressProgress) {
		t.Fatalf("the finished summary was not re-opened: %v", h.a.dialog)
	}
	if !strings.Contains(h.view(), "compression complete") && !strings.Contains(h.view(), "Final archive size") {
		t.Fatalf("the re-opened window lost its result:\n%s", h.view())
	}
	h.press("esc")
	if h.a.dialog != nil {
		t.Fatal("Esc did not dismiss the finished summary")
	}
}

// c is the only key that stops a compression from its window.
func TestCompressionWindowCancelIsC(t *testing.T) {
	h, env, _ := p4App(t, nil)
	busyFolder(t, h, env)
	h.focus("busy")
	h.press("z")
	h.waitDialog(dlgCompress)
	h.chooseFormat("TAR.XZ")
	h.typeText("stopped", false)
	h.press("enter")
	h.startJob(true)
	h.waitDialog(dlgCompressProgress)
	h.press("c")
	h.until("canceled", func() bool {
		cp := h.a.compressProgress
		return cp != nil && cp.finished
	})
	if fileExists(filepath.Join(env.src, "stopped.tar.xz")) {
		t.Fatal("a cancelled compression published its archive")
	}
	h.press("esc")
}

// Running in the background from the start shows progress in the status row
// and nothing on the screen.
func TestCompressionRunsInTheBackground(t *testing.T) {
	h, env, _ := p4App(t, nil)
	busyFolder(t, h, env)
	h.focus("busy")
	h.press("z")
	h.waitDialog(dlgCompress)
	h.chooseFormat("TAR.XZ")
	h.typeText("in-bg", false)
	h.press("enter")
	h.startJob(false)
	if h.a.dialog != nil {
		t.Fatalf("a window opened for a background compression: %v", h.a.dialog)
	}
	out := filepath.Join(env.src, "in-bg.tar.xz")
	h.untilWithin("archive written", 60*time.Second, func() bool { return fileExists(out) })
	h.idle()
}
