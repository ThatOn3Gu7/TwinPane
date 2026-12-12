package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// A slow fake FFmpeg: it writes a few progress lines, then creates the output.
// The pause makes it possible to act while the job runs, which is the point of
// these tests.
func installSlowFFmpeg(t *testing.T, h *harness, env *opsEnv) string {
	t.Helper()
	dir := filepath.Join(env.root, "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ff := filepath.Join(dir, "ffmpeg")
	body := "#!/bin/sh\n" +
		"if [ \"$1\" = \"-version\" ]; then echo 'ffmpeg version 6.1.1-test'; exit 0; fi\n" +
		"out=\"\"; for a in \"$@\"; do out=\"$a\"; done\n" +
		"for i in 1 2 3 4 5 6; do printf 'out_time_ms=%d\\n' $((i*200000)); sleep 0.15; done\n" +
		"head -c 512 /dev/zero > \"$out\"\n"
	if err := os.WriteFile(ff, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(dir, "ffprobe")
	if err := os.WriteFile(probe, []byte("#!/bin/sh\necho 'duration=60.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.a.lookPath = func(name string) (string, error) {
		switch name {
		case "ffmpeg", "ffprobe":
			return filepath.Join(dir, name), nil
		}
		return "", os.ErrNotExist
	}
	h.a.ffmpegPath = ""
	return ff
}

func slowVideoApp(t *testing.T) (*harness, *opsEnv) {
	t.Helper()
	h, env := newOpsApp(t, nil, nil)
	for _, name := range []string{"one.mp4", "two.mp4"} {
		if err := os.WriteFile(filepath.Join(env.src, name), []byte(strings.Repeat("v", 2048)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h.exec(h.a.Panel(0).Load(env.src, "", 0))
	h.until("videos listed", func() bool { return !h.a.Panel(0).Loading() })
	installSlowFFmpeg(t, h, env)
	return h, env
}

// startVideoJob opens V, starts the conversion and picks the answer.
func startVideoJob(t *testing.T, h *harness, watch bool) {
	t.Helper()
	h.press("V")
	h.waitDialog(dlgVideo)
	h.press("enter")
	h.startJob(watch)
}

// Esc leaves a running conversion: the window closes, the job keeps going,
// and the task list is the way back.
func TestVideoWindowCanBeLeftWhileConverting(t *testing.T) {
	h, env := slowVideoApp(t)
	h.focus("one.mp4")
	startVideoJob(t, h, true)
	h.waitDialog(dlgVideoProgress)
	if !strings.Contains(h.view(), "Esc leave it running") {
		t.Fatalf("the window does not say it can be left:\n%s", h.view())
	}

	h.press("esc")
	if h.a.dialog != nil {
		t.Fatalf("Esc must leave the window, not stay on it:\n%s", h.view())
	}
	if n := h.a.notice; n == nil || !strings.Contains(n.head+" "+n.msg, "background") {
		t.Fatalf("leaving does not report the job is still running: %+v", h.a.notice)
	}
	// The conversion is not cancelled: it finishes and publishes its file.
	h.until("converted in the background", func() bool {
		return fileExists(filepath.Join(env.src, "one.small.mp4"))
	})
	h.idle()
	if h.a.tasks.latestActive() != nil {
		t.Fatal("the job is still running after it wrote its file")
	}
}

// The way back from the task list re-opens the same window, with its bar.
func TestVideoJobReopensFromTheTaskList(t *testing.T) {
	h, env := slowVideoApp(t)
	h.focus("one.mp4")
	startVideoJob(t, h, true)
	h.waitDialog(dlgVideoProgress)
	h.press("esc")
	h.press("t") // the task list
	if !h.a.tasks.showing {
		t.Fatal("t did not open the task list")
	}
	h.press("enter") // watch the selected (running) task
	if !h.dialogKind(dlgVideoProgress) {
		t.Fatalf("Enter in the task list did not re-open the conversion window: %v", h.a.dialog)
	}
	if !strings.Contains(h.view(), "one.small.mp4") && !strings.Contains(h.view(), "Converting") {
		t.Fatalf("the re-opened window lost its job:\n%s", h.view())
	}
	// Leave again and let it finish.
	h.press("esc")
	h.until("converted", func() bool { return fileExists(filepath.Join(env.src, "one.small.mp4")) })
	h.idle()
}

// "Run in the background" starts the job without a window at all, and the
// status row carries the progress while it runs.
func TestVideoRunsInTheBackgroundFromTheStart(t *testing.T) {
	h, env := slowVideoApp(t)
	h.focus("one.mp4")
	startVideoJob(t, h, false)
	if h.a.dialog != nil {
		t.Fatalf("a window opened for a background job: %v", h.a.dialog)
	}
	h.until("converted", func() bool { return fileExists(filepath.Join(env.src, "one.small.mp4")) })
	h.idle()
}

// c cancels; it is the only key that stops work in the window.
func TestVideoWindowCancelsOnlyOnC(t *testing.T) {
	h, env := slowVideoApp(t)
	h.focus("one.mp4")
	startVideoJob(t, h, true)
	h.waitDialog(dlgVideoProgress)
	h.press("c")
	if !h.dialogKind(dlgVideoProgress) {
		t.Fatal("c must keep the window open while the job stops")
	}
	h.until("canceled summary", func() bool {
		vp := h.a.videoProgress
		return vp != nil && vp.finished
	})
	if !strings.Contains(h.view(), "canceled") {
		t.Fatalf("the summary does not report the cancellation:\n%s", h.view())
	}
	h.press("esc")
	if h.a.dialog != nil {
		t.Fatal("Esc must dismiss the finished summary")
	}
	if fileExists(filepath.Join(env.src, "one.small.mp4")) {
		t.Fatal("a cancelled conversion published a file")
	}
}

// Several marked videos become one job each (batch), with a name per file, and
// a single answer to the start question covers them all.
func TestVideoBatchIsOneJobPerFile(t *testing.T) {
	h, env := slowVideoApp(t)
	h.focus("one.mp4")
	h.press(" ")
	h.focus("two.mp4")
	h.press(" ")
	h.send(tea.WindowSizeMsg{Width: 200, Height: 30})
	h.press("V")
	h.waitDialog(dlgVideo)
	if !strings.Contains(h.view(), "2 videos are converted separately") {
		t.Fatalf("the batch is not explained:\n%s", h.view())
	}
	h.press("enter")
	h.startJob(false) // background: two windows would fight for the screen
	h.until("both converted", func() bool {
		return fileExists(filepath.Join(env.src, "one.small.mp4")) &&
			fileExists(filepath.Join(env.src, "two.small.mp4"))
	})
	if fileExists(filepath.Join(env.src, "joined.mp4")) {
		t.Fatal("a batch wrote a joined file")
	}
	h.idle()
	if n := len(h.a.videoJobs); n != 2 {
		t.Fatalf("batch jobs = %d, want 2", n)
	}
}

// A batch can be watched too: each job owns its own task, and the window can
// be left while the others continue.
func TestVideoBatchCanBeWatched(t *testing.T) {
	h, env := slowVideoApp(t)
	h.focus("one.mp4")
	h.press(" ")
	h.focus("two.mp4")
	h.press(" ")
	h.press("V")
	h.waitDialog(dlgVideo)
	h.press("enter")
	h.startJob(true)
	h.waitDialog(dlgVideoProgress)
	if len(h.a.videoJobs) != 2 {
		t.Fatalf("jobs = %d, want 2", len(h.a.videoJobs))
	}
	h.press("esc") // leave the one on screen; both keep going
	h.until("both converted", func() bool {
		return fileExists(filepath.Join(env.src, "one.small.mp4")) &&
			fileExists(filepath.Join(env.src, "two.small.mp4"))
	})
	h.idle()
}

// The start question is answered by b, and Esc takes the watching default
// rather than dropping the job.
func TestJobStartQuestionKeys(t *testing.T) {
	h, _ := slowVideoApp(t)
	h.focus("one.mp4")
	h.press("V")
	h.waitDialog(dlgVideo)
	h.press("enter")
	h.waitDialog(dlgJobStart)
	v := h.view()
	if !strings.Contains(v, "watch it or leave it running") || !strings.Contains(v, "Run in the background (b)") {
		t.Fatalf("the question is not shown:\n%s", v)
	}
	if !strings.Contains(h.footer(), "background") {
		t.Fatalf("the footer does not mention the background: %q", h.footer())
	}
	if h.a.tasks.activeCount() != 0 {
		t.Fatal("the job started before the question was answered")
	}
	h.press("b")
	if h.a.tasks.activeCount() != 1 {
		t.Fatalf("b did not start the job: %d active", h.a.tasks.activeCount())
	}
	h.until("converted", func() bool { return fileExists(filepath.Join(h.a.panels[0].Path(), "one.small.mp4")) })
	h.idle()
}

// The hint bar and the menu offer V for a marked set of videos, since that is
// a batch conversion now.
func TestVideoOfferedForAMarkedSet(t *testing.T) {
	h, _ := slowVideoApp(t)
	h.focus("one.mp4")
	h.press(" ")
	h.focus("two.mp4")
	h.press(" ")
	h.send(tea.WindowSizeMsg{Width: 200, Height: 30})
	if f := h.footer(); !strings.Contains(f, "video") {
		t.Fatalf("the hint bar does not offer video for a marked set: %q", f)
	}
	h.press("M")
	h.waitDialog(dlgMenu)
	var labels []string
	for _, it := range h.a.dialog.list {
		labels = append(labels, it.label+" "+it.detail)
	}
	if !strings.Contains(strings.Join(labels, "\n"), "shrink 2 videos, one file each") {
		t.Fatalf("the menu does not offer the batch: %v", labels)
	}
	h.press("esc")
	// A mixed selection is not offered: V would refuse it anyway.
	h.focus("a.txt")
	h.press(" ")
	if f := h.footer(); strings.Contains(f, "video") {
		t.Fatalf("the hint bar offers video for a mixed selection: %q", f)
	}
}
