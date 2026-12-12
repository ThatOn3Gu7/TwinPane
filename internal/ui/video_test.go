package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ThatOn3Gu7/TwinPane/internal/video"
)

// installFakeFFmpeg puts an executable ffmpeg (and ffprobe) on the test's
// $PATH through the harness's LookPath, so the dialog opens as it would on a
// machine with FFmpeg installed.
func installFakeFFmpeg(t *testing.T, h *harness, env *opsEnv) string {
	t.Helper()
	dir := filepath.Join(env.root, "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ff := filepath.Join(dir, "ffmpeg")
	body := "#!/bin/sh\n" +
		"if [ \"$1\" = \"-version\" ]; then echo 'ffmpeg version 6.1.1-test'; exit 0; fi\n" +
		"out=\"\"; for a in \"$@\"; do out=\"$a\"; done\n" +
		"printf 'out_time_ms=1000000\\n'\n" +
		"head -c 512 /dev/zero > \"$out\"\n"
	if err := os.WriteFile(ff, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(dir, "ffprobe")
	if err := os.WriteFile(probe, []byte("#!/bin/sh\necho 'duration=60.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env.env["TWINPANE_TEST_FFMPEG"] = ff
	h.a.lookPath = func(name string) (string, error) {
		switch name {
		case "ffmpeg", ff:
			return ff, nil
		case "ffprobe":
			return probe, nil
		}
		return "", os.ErrNotExist
	}
	h.a.ffmpegPath = ""
	return ff
}

func videoApp(t *testing.T) (*harness, *opsEnv) {
	t.Helper()
	h, env := newOpsApp(t, nil, nil)
	// a video next to the text files
	if err := os.WriteFile(filepath.Join(env.src, "holiday.mp4"), []byte(strings.Repeat("v", 2048)), 0o644); err != nil {
		t.Fatal(err)
	}
	h.exec(h.a.Panel(0).Load(env.src, "", 0))
	h.until("video listed", func() bool { return !h.a.Panel(0).Loading() })
	installFakeFFmpeg(t, h, env)
	return h, env
}

// V on a video opens the dialog with the three rows, and Enter converts it.
func TestVideoDialogConverts(t *testing.T) {
	h, env := videoApp(t)
	h.focus("holiday.mp4")
	h.press("V")
	h.waitDialog(dlgVideo)
	v := h.view()
	for _, want := range []string{"Shrink (re-encode)", "Quality", "balanced", "Size", "keep original", "holiday.small.mp4"} {
		if !strings.Contains(v, want) {
			t.Fatalf("video dialog lacks %q:\n%s", want, v)
		}
	}
	h.press("enter")
	h.startJob(true) // watch it, as the question offers
	h.until("converted", func() bool { return fileExists(filepath.Join(env.src, "holiday.small.mp4")) })
	out, err := os.Stat(filepath.Join(env.src, "holiday.small.mp4"))
	if err != nil || out.Size() != 512 {
		t.Fatalf("output = %v %v", out, err)
	}
	if fi, _ := os.Stat(filepath.Join(env.src, "holiday.mp4")); fi.Size() != 2048 {
		t.Fatal("the source must not change")
	}
	h.idle()
	if msg := h.reported(); !strings.Contains(msg, "Compressed holiday.small.mp4") && !strings.Contains(msg, "holiday.small.mp4") {
		t.Fatalf("the result is not reported: %q", msg)
	}
}

// V is refused, with a reason, for anything that is not a video file.
func TestVideoRefusedForOtherFiles(t *testing.T) {
	h, _ := videoApp(t)
	h.focus("a.txt")
	h.press("V")
	if h.a.dialog != nil {
		t.Fatalf("a dialog opened for a text file:\n%s", h.view())
	}
	if msg := h.reported(); !strings.Contains(msg, "not a video") {
		t.Fatalf("refusal = %q", msg)
	}
}

// Without FFmpeg the dialog does not open: the pop-up says what to install.
func TestVideoRequiresFFmpeg(t *testing.T) {
	h, env := newOpsApp(t, nil, nil)
	os.WriteFile(filepath.Join(env.src, "holiday.mp4"), []byte("v"), 0o644)
	h.exec(h.a.Panel(0).Load(env.src, "", 0))
	h.until("listed", func() bool { return !h.a.Panel(0).Loading() })
	h.a.lookPath = func(string) (string, error) { return "", os.ErrNotExist }
	h.a.ffmpegPath = ""
	h.focus("holiday.mp4")
	h.press("V")
	if h.a.dialog != nil {
		t.Fatal("the dialog opened without FFmpeg")
	}
	if msg := h.reported(); !strings.Contains(msg, "pkg install ffmpeg") {
		t.Fatalf("reason = %q", msg)
	}
}

// The mode row switches to repackaging and back, and takes the file name
// with it; the quality row is ignored while repackaging.
func TestVideoModeRowAndPrefs(t *testing.T) {
	h, env := videoApp(t)
	h.focus("holiday.mp4")
	h.press("V")
	h.waitDialog(dlgVideo)
	h.press("down") // mode: shrink -> repackage
	if !strings.Contains(h.view(), "Repackage (no re-encode)") {
		t.Fatalf("mode did not change:\n%s", h.view())
	}
	if !strings.Contains(h.view(), "holiday.mp4") || strings.Contains(h.view(), "holiday.small.mp4") {
		t.Fatalf("the name did not follow the mode:\n%s", h.view())
	}
	if got := h.a.dialog.selectors[0].value(); !strings.Contains(got, "Repackage") {
		t.Fatalf("mode row = %q", got)
	}
	h.press("down") // back to shrink
	if !strings.Contains(h.view(), "holiday.small.mp4") {
		t.Fatalf("the name did not come back:\n%s", h.view())
	}
	os.MkdirAll(filepath.Join(env.root, "config"), 0o755)
	h.press("pgdown") // quality: balanced -> smallest, and that is persisted
	if got := video.Qualities[h.a.videoQuality].Name; got != "smallest" {
		t.Fatalf("quality = %q", got)
	}
	h.press("pgdown") // already the smallest: stays there
	if got := video.Qualities[h.a.videoQuality].Name; got != "smallest" {
		t.Fatalf("quality wrapped at the end: %q", got)
	}
	h.press("esc")
	if h.a.dialog != nil {
		t.Fatal("Esc must close the dialog")
	}
	if h.a.settingsErr != nil {
		t.Fatalf("saving settings failed: %v", h.a.settingsErr)
	}
	// The choices are written to settings.json, so the next run starts there.
	b, err := os.ReadFile(filepath.Join(env.root, "config", "settings.json"))
	if err != nil {
		t.Fatalf("settings not written: %v", err)
	}
	if !strings.Contains(string(b), `"video"`) && !strings.Contains(string(b), `"quality"`) {
		t.Fatalf("the video section is missing:\n%s", b)
	}
	// Quality is stored one-based: the "smallest" of three qualities is 3.
	for _, want := range []string{`"quality": 3`, `"mode": "shrink"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("settings lack %s:\n%s", want, b)
		}
	}
}

// Several selected videos are joined, and repackaging refuses them.
func TestVideoSeveralFiles(t *testing.T) {
	h, env := videoApp(t)
	os.WriteFile(filepath.Join(env.src, "second.mkv"), []byte("w"), 0o644)
	h.exec(h.a.Panel(0).Load(env.src, "", 0))
	h.until("listed", func() bool { return !h.a.Panel(0).Loading() })
	h.focus("holiday.mp4")
	h.press(" ")
	h.focus("second.mkv")
	h.press(" ")
	// the hint bar only grows when there is room, so give the window some
	h.send(tea.WindowSizeMsg{Width: 200, Height: 30})
	h.press("V")
	h.waitDialog(dlgVideo)
	if !strings.Contains(h.view(), "2 videos are converted separately") {
		t.Fatalf("several files not explained:\n%s", h.view())
	}
	h.press("down") // repackaging several files is refused, in the dialog
	if !strings.Contains(h.view(), "always re-encoded") {
		t.Fatalf("repackaging several files was not refused:\n%s", h.view())
	}
	if strings.Contains(h.a.dialog.selectors[0].value(), "Repackage") {
		t.Fatal("the mode changed anyway")
	}
}

// The Settings screen shows the FFmpeg path row with what was found.
func TestSettingsVideoRows(t *testing.T) {
	h, _ := videoApp(t)
	h.press("f9")
	h.a.settingsScr.sel = 0
	// walk to the video group
	for i := 0; i < len(h.a.settingsRows()); i++ {
		if r := h.a.settingsRows()[h.a.settingsScr.sel]; r.id == rowFFmpeg {
			break
		}
		h.press("down")
	}
	v := h.view()
	if !strings.Contains(v, "FFmpeg program") || !strings.Contains(v, "6.1.1-test") {
		t.Fatalf("the FFmpeg row does not show what was found:\n%s", v)
	}
	h.press("down") // the row under FFmpeg is the default mode
	if !strings.Contains(h.view(), "Default mode") {
		t.Fatalf("the mode row is missing:\n%s", h.view())
	}
}

// The hint bar offers V on a video and not on a text file.
func TestVideoHint(t *testing.T) {
	h, _ := videoApp(t)
	h.focus("holiday.mp4")
	// A wide window: the bar drops its last chips on a narrow one.
	h.send(tea.WindowSizeMsg{Width: 200, Height: 30})
	if f := h.footer(); !strings.Contains(f, "video") {
		t.Fatalf("the hint bar lacks the video action: %q", f)
	}
	h.focus("a.txt")
	if f := h.footer(); strings.Contains(f, "video") {
		t.Fatalf("the video hint is offered for a text file: %q", f)
	}
}
