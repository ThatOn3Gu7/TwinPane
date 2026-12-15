package video

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
)

// fakeTool writes an executable shell script and returns its path.
func fakeTool(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A job publishes its temporary file only when FFmpeg succeeded, and the
// original is never touched.
func TestRunShrinkPublishesAndKeepsSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "holiday.mov")
	if err := os.WriteFile(src, []byte(strings.Repeat("x", 4096)), 0o644); err != nil {
		t.Fatal(err)
	}
	// The fake ffmpeg writes the file named by its last argument and prints
	// one progress line, like the real one with -progress pipe:1.
	tool := fakeTool(t, dir, "ffmpeg", `
out=""
for a in "$@"; do out="$a"; done
printf 'out_time_ms=2000000\n'
head -c 1024 /dev/zero > "$out"
`)
	out := filepath.Join(dir, "holiday.small.mp4")
	var last ops.Progress
	res := Run(context.Background(), Request{
		Mode: Shrink, Sources: []string{src}, Output: out, Tool: tool,
		Quality: 1, Width: 0,
	}, ops.Hooks{Progress: func(p ops.Progress) { last = p }})

	if res.Fatal != nil {
		t.Fatalf("Run: %v", res.Fatal)
	}
	if !res.Created() || res.Output != out {
		t.Fatalf("not created: %+v", res)
	}
	if fi, err := os.Stat(out); err != nil || fi.Size() != 1024 {
		t.Fatalf("output = %v, %v", fi, err)
	}
	if fi, err := os.Stat(src); err != nil || fi.Size() != 4096 {
		t.Fatalf("the source changed: %v %v", fi, err)
	}
	if last.Phase != "compressing" || last.DoneBytes != last.TotalBytes || last.TotalBytes == 0 {
		t.Fatalf("progress ended at %+v", last)
	}
	// Nothing temporary is left behind.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ops.TempPrefix) {
			t.Fatalf("temporary file left: %s", e.Name())
		}
	}
}

// Arguments: Shrink re-encodes H.264/AAC at the chosen quality, Repackage
// copies the streams, and both put the MP4 index first.
func TestArgsForBothModes(t *testing.T) {
	shrink := strings.Join(args(Request{Mode: Shrink, Quality: 2, Width: 2}, "in.webm", "out.mp4", Info{}), " ")
	for _, want := range []string{"-c:v libx264", "-crf 28", "-c:a aac", "-movflags +faststart", "scale=", "min(1280,iw)", "-f mp4 out.mp4", "-i in.webm"} {
		if !strings.Contains(shrink, want) {
			t.Errorf("shrink args lack %q: %s", want, shrink)
		}
	}
	if strings.Contains(shrink, "-c copy") {
		t.Errorf("shrink must re-encode: %s", shrink)
	}
	repack := strings.Join(args(Request{Mode: Repackage}, "in.mkv", "out.mp4", Info{}), " ")
	if !strings.Contains(repack, "-c copy") || !strings.Contains(repack, "+faststart") {
		t.Errorf("repackage args = %s", repack)
	}
	if strings.Contains(repack, "libx264") {
		t.Errorf("repackage must not re-encode: %s", repack)
	}
	// Keeping the original size adds no scale filter.
	if strings.Contains(strings.Join(args(Request{Mode: Shrink, Width: 0}, "a", "b.mp4", Info{}), " "), "-vf") {
		t.Error("keeping the original size must not scale")
	}
}

// A failing FFmpeg publishes nothing and leaves the old file alone.
func TestRunFailureKeepsExistingOutput(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.mp4")
	os.WriteFile(src, []byte("source"), 0o644)
	out := filepath.Join(dir, "out.mp4")
	os.WriteFile(out, []byte("old"), 0o644)
	tool := fakeTool(t, dir, "ffmpeg", "echo 'boom: invalid data' >&2; exit 1\n")

	res := Run(context.Background(), Request{Mode: Shrink, Sources: []string{src}, Output: out, Tool: tool, Overwrite: true}, ops.Hooks{})
	if res.Fatal == nil {
		t.Fatal("a failing ffmpeg must fail the job")
	}
	if !strings.Contains(res.Fatal.Error(), "invalid data") {
		t.Fatalf("the error should carry ffmpeg's line: %v", res.Fatal)
	}
	if b, _ := os.ReadFile(out); string(b) != "old" {
		t.Fatalf("an existing output was replaced: %q", b)
	}
	if res.Created() {
		t.Fatal("Created must be false")
	}
}

// Without Overwrite an existing output is never replaced.
func TestRunRefusesExistingOutput(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.mp4")
	os.WriteFile(src, []byte("source"), 0o644)
	out := filepath.Join(dir, "out.mp4")
	os.WriteFile(out, []byte("old"), 0o644)
	tool := fakeTool(t, dir, "ffmpeg", "for a in \"$@\"; do o=\"$a\"; done; echo new > \"$o\"\n")

	res := Run(context.Background(), Request{Mode: Shrink, Sources: []string{src}, Output: out, Tool: tool}, ops.Hooks{})
	if res.Fatal == nil || !errors.Is(res.Fatal, ErrExists) {
		t.Fatalf("want ErrExists, got %v", res.Fatal)
	}
	if b, _ := os.ReadFile(out); string(b) != "old" {
		t.Fatalf("the output was replaced anyway: %q", b)
	}
}

// Cancelling stops FFmpeg, reports a cancel and removes the temporary file.
func TestRunCancelLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.mp4")
	os.WriteFile(src, []byte("source"), 0o644)
	tool := fakeTool(t, dir, "ffmpeg", "sleep 30\n")

	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	start := time.Now()
	res := Run(ctx, Request{Mode: Shrink, Sources: []string{src}, Output: filepath.Join(dir, "out.mp4"), Tool: tool}, ops.Hooks{})
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cancel took %v", elapsed)
	}
	if !res.Canceled || res.Fatal != nil {
		t.Fatalf("want a cancel, got %+v", res)
	}
	if _, err := os.Stat(filepath.Join(dir, "out.mp4")); !os.IsNotExist(err) {
		t.Fatal("a cancelled job must not publish")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ops.TempPrefix) {
			t.Fatalf("temporary file left: %s", e.Name())
		}
	}
}

// The probe reads ffprobe's key=value output; a missing ffprobe is not an
// error, it just means the progress bar has no denominator.
func TestProbeReadsInfo(t *testing.T) {
	dir := t.TempDir()
	probe := fakeTool(t, dir, "ffprobe", `cat <<'X'
codec_name=h264
width=1920
height=1080
codec_type=video
codec_name=aac
codec_type=audio
duration=90.000000
X
`)
	in := Probe(Capability{Probe: probe}, "whatever.mp4")
	if in.Width != 1920 || in.Height != 1080 || in.VideoCodec != "h264" || in.AudioCodec != "aac" {
		t.Fatalf("probe = %+v", in)
	}
	if in.Duration != 90*time.Second {
		t.Fatalf("duration = %v", in.Duration)
	}
	if got := Describe(in); got != "1920x1080 · 1m30s · h264" {
		t.Fatalf("Describe = %q", got)
	}
	if Probe(Capability{}, "x").Known() {
		t.Fatal("without ffprobe nothing is known")
	}
}

// Detection prefers a custom path, then $PATH, and explains a miss.
func TestDetect(t *testing.T) {
	dir := t.TempDir()
	ff := fakeTool(t, dir, "ffmpeg", "echo 'ffmpeg version 6.1.1-static Copyright'; exit 0\n")
	look := func(name string) (string, error) {
		if name == "ffmpeg" || name == ff {
			return ff, nil
		}
		return "", errors.New("not found")
	}
	// On $PATH.
	c := Detect(look, "")
	if !c.Available || c.Tool != ff || c.Version != "6.1.1-static" {
		t.Fatalf("detect = %+v", c)
	}
	if c.Probe != "" {
		t.Fatalf("no ffprobe found means no probe: %+v", c)
	}
	// A custom path is used.
	if c := Detect(look, ff); !c.Available || c.Tool != ff {
		t.Fatalf("custom path: %+v", c)
	}
	// A custom path that does not exist is reported, not ignored.
	c = Detect(look, "/nope/ffmpeg")
	if c.Available || !strings.Contains(c.Reason, "/nope/ffmpeg") || !strings.Contains(c.Reason, "Settings") {
		t.Fatalf("bad custom path: %+v", c)
	}
	// Nothing installed: the reason names the package.
	c = Detect(func(string) (string, error) { return "", errors.New("no") }, "")
	if c.Available || !strings.Contains(c.Reason, "pkg install ffmpeg") {
		t.Fatalf("missing ffmpeg: %+v", c)
	}
	if err := c.Check(1); err == nil {
		t.Fatal("Check must refuse an unavailable capability")
	}
}

func TestValidate(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.mp4")
	cases := []struct {
		name string
		req  Request
		want string
	}{
		{"no sources", Request{Mode: Shrink, Output: filepath.Join(dir, "o.mp4")}, "no video"},
		{"relative output", Request{Mode: Shrink, Sources: []string{src}, Output: "o.mp4"}, "absolute"},
		{"not mp4", Request{Mode: Shrink, Sources: []string{src}, Output: filepath.Join(dir, "o.mkv")}, ".mp4"},
		{"output is the source", Request{Mode: Shrink, Sources: []string{src}, Output: src}, "source"},
		{"repackage several", Request{Mode: Repackage, Sources: []string{src, src}, Output: filepath.Join(dir, "o.mp4")}, "one video"},
		{"shrink several", Request{Mode: Shrink, Sources: []string{src, src}, Output: filepath.Join(dir, "o.mp4")}, "one video"},
		{"unknown mode", Request{Mode: "spin", Sources: []string{src}, Output: filepath.Join(dir, "o.mp4")}, "unknown mode"},
	}
	for _, tc := range cases {
		err := validate(tc.req)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: validate = %v, want %q", tc.name, err, tc.want)
		}
	}
	if err := validate(Request{Mode: Shrink, Sources: []string{src}, Output: filepath.Join(dir, "o.mp4")}); err != nil {
		t.Fatalf("a valid request was refused: %v", err)
	}
}

// Names: shrinking adds .small, repackaging replaces the extension.
func TestSuggestNameAndExtensions(t *testing.T) {
	cases := map[string][2]string{
		"Holiday.MOV":    {"Holiday.small.mp4", "Holiday.mp4"},
		"clip.final.mkv": {"clip.final.small.mp4", "clip.final.mp4"},
		"no-extension":   {"no-extension.small.mp4", "no-extension.mp4"},
	}
	for in, want := range cases {
		if got := SuggestName(in, Shrink); got != want[0] {
			t.Errorf("shrink %q = %q, want %q", in, got, want[0])
		}
		if got := SuggestName(in, Repackage); got != want[1] {
			t.Errorf("repackage %q = %q, want %q", in, got, want[1])
		}
	}
	for _, ok := range []string{"a.mp4", "A.MKV", "x.webm", "y.m2ts"} {
		if !HasVideoExt(ok) {
			t.Errorf("%q should be a video", ok)
		}
	}
	for _, no := range []string{"a.txt", "mp4", ".mp4", "a.mp", "a.mp3"} {
		if HasVideoExt(no) {
			t.Errorf("%q should not be a video", no)
		}
	}
}
