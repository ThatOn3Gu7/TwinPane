package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ThatOn3Gu7/TwinPane/internal/compress"
	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
	"github.com/ThatOn3Gu7/TwinPane/internal/video"
)

// compressSpec is a small, real compression job (TAR writes no compressed
// stream, so it is quick and needs no external tool).
func compressSpec(t *testing.T, dir string) Spec {
	t.Helper()
	src := filepath.Join(dir, "one.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	return Spec{
		Kind:    Compress,
		Title:   "Creating TAR",
		Sources: []string{src},
		Dest:    filepath.Join(dir, "out.tar"),
		Compress: &compress.Request{
			Format:  compress.TAR,
			Level:   compress.DefaultLevelIndex,
			Sources: []string{src},
			Output:  filepath.Join(dir, "out.tar"),
		},
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := &State{ID: "job-1", Spec: compressSpec(t, dir), Started: time.Now(), Updated: time.Now()}
	st.Progress = ops.Progress{Phase: "compressing", DoneBytes: 42, TotalBytes: 100}
	path := Path(dir, st.ID)
	if err := Save(path, st); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != st.ID || got.Spec.Kind != Compress || got.Progress.DoneBytes != 42 {
		t.Fatalf("state did not round-trip: %+v", got)
	}
	// Saving replaces atomically: the folder never holds a broken file.
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("state file missing: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("a temporary file was left behind: %s", e.Name())
		}
	}
}

func TestLoadDirNewestFirstAndBadFilesApart(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for i, id := range []string{"old", "new", "middle"} {
		st := &State{ID: id, Spec: compressSpec(t, dir), Started: now.Add(time.Duration(i) * time.Minute)}
		if err := Save(Path(dir, id), st); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(Path(dir, "broken"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	files, bad := LoadDir(dir)
	if len(files) != 3 {
		t.Fatalf("want 3 readable state files, got %d (%v)", len(files), bad)
	}
	if files[0].State.ID != "middle" || files[2].State.ID != "old" {
		t.Fatalf("states are not newest first: %s, %s, %s",
			files[0].State.ID, files[1].State.ID, files[2].State.ID)
	}
	if len(bad) != 1 || !errors.Is(bad[0], nil) && !strings.Contains(bad[0].Error(), "broken") {
		t.Fatalf("the damaged file is not reported apart: %v", bad)
	}
}

func TestCancelAndCanceled(t *testing.T) {
	dir := t.TempDir()
	st := &State{ID: "j", Spec: compressSpec(t, dir)}
	path := Path(dir, st.ID)
	if err := Save(path, st); err != nil {
		t.Fatal(err)
	}
	if Canceled(path) {
		t.Fatal("a fresh job reports a cancel request")
	}
	if err := Cancel(path); err != nil {
		t.Fatal(err)
	}
	if !Canceled(path) {
		t.Fatal("the cancel request was not seen")
	}
	if err := Cancel("not-a-state-path"); err == nil {
		t.Fatal("cancelling something that is not a state file must fail")
	}
	Remove(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("Remove kept the state file")
	}
	if Canceled(path) {
		t.Fatal("Remove kept the cancel request")
	}
}

func TestLiveAndStale(t *testing.T) {
	now := time.Now()
	running := &State{Started: now.Add(-time.Hour), Updated: now}
	if !running.Live(now, StaleAfter) {
		t.Fatal("a job that just updated is not live")
	}
	running.Updated = now.Add(-2 * StaleAfter)
	if running.Live(now, StaleAfter) {
		t.Fatal("a job that stopped updating is still live")
	}
	done := &State{Updated: now, Done: true}
	if done.Live(now, StaleAfter) {
		t.Fatal("a finished job is live")
	}
}

func TestSpecValid(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec Spec
		ok   bool
	}{
		{"video without request", Spec{Kind: Video}, false},
		{"video without output", Spec{Kind: Video, Video: &video.Request{Sources: []string{"/a.mp4"}}}, false},
		{"video ok", Spec{Kind: Video, Video: &video.Request{Sources: []string{"/a.mp4"}, Output: "/b.mp4"}}, true},
		{"compress without request", Spec{Kind: Compress}, false},
		{"unknown format", Spec{Kind: Compress, Compress: &compress.Request{
			Format: "rar", Sources: []string{"/a"}, Output: "/a.rar"}}, false},
		{"unknown kind", Spec{Kind: "sync"}, false},
	} {
		err := tc.spec.Valid()
		if tc.ok && err != nil {
			t.Errorf("%s: unexpected error %v", tc.name, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s: expected an error", tc.name)
		}
	}
}

// RunState performs the job and leaves a finished state with an outcome, and
// the output really exists: this is the whole worker, in-process.
func TestRunStateCompressesAndReports(t *testing.T) {
	dir := t.TempDir()
	st := &State{ID: "job-run", Spec: compressSpec(t, dir), Started: time.Now()}
	path := Path(dir, st.ID)
	if err := Save(path, st); err != nil {
		t.Fatal(err)
	}
	if err := RunState(path); err != nil {
		t.Fatal(err)
	}
	done, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !done.Done || done.Outcome == nil {
		t.Fatalf("the worker left no outcome: %+v", done)
	}
	if done.PID != 0 {
		t.Fatalf("a finished job still claims a live worker (pid %d)", done.PID)
	}
	if !done.Outcome.Created() || done.Outcome.Output == "" {
		t.Fatalf("the outcome does not report the archive: %+v", done.Outcome)
	}
	if _, err := os.Stat(done.Spec.Dest); err != nil {
		t.Fatalf("the worker did not write the archive: %v", err)
	}
	if done.Outcome.Status != "success" || done.Outcome.Level() != "ok" {
		t.Fatalf("a clean run is not reported as such: %+v", done.Outcome)
	}
}

// A cancel request stops the job at its next safe point, and the result is a
// cancellation rather than a failure. The engine here is a fake that does
// exactly what the real one does — wait for the context and give up — so the
// test measures this package's contract (request seen, context cancelled,
// outcome recorded) and not how fast gzip happens to be.
func TestRunStateStopsOnCancelRequest(t *testing.T) {
	dir := t.TempDir()
	st := &State{ID: "job-cancel", Started: time.Now(), Spec: compressSpec(t, dir)}
	path := Path(dir, st.ID)
	if err := Save(path, st); err != nil {
		t.Fatal(err)
	}
	stubbed(t, func(ctx context.Context) compress.Result {
		<-ctx.Done()
		return compress.Result{
			Output:   st.Spec.Dest,
			Canceled: true,
			Fatal:    ctx.Err(),
		}
	})
	go func() {
		time.Sleep(20 * time.Millisecond)
		_ = Cancel(path)
	}()
	if err := RunState(path); err != nil {
		t.Fatal(err)
	}
	done, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if done.Outcome == nil {
		t.Fatalf("no outcome after a cancel: %+v", done)
	}
	if !done.Outcome.Canceled {
		t.Fatalf("the cancellation was not reported: %+v", done.Outcome)
	}
	if done.Outcome.Level() == "ok" {
		t.Fatalf("a cancelled job is reported as a success: %+v", done.Outcome)
	}
	// The request is spent with the job, so a later job cannot be struck by it.
	if Canceled(path) {
		t.Fatal("the cancel request outlived the job")
	}
}

// stubbed puts a fake compression engine in place of the real one for one test.
func stubbed(t *testing.T, fn func(context.Context) compress.Result) {
	t.Helper()
	orig := compressCreate
	compressCreate = func(ctx context.Context, req compress.Request, hooks ops.Hooks) compress.Result {
		hooks.Progress(ops.Progress{Phase: "compressing", DoneBytes: 1, TotalBytes: 2})
		return fn(ctx)
	}
	t.Cleanup(func() { compressCreate = orig })
}

// Prune forgets old finished jobs and keeps running ones and newer formats.
func TestPruneKeepsRunningAndNewer(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	running := &State{ID: "running", Spec: compressSpec(t, dir), Started: now, Updated: now}
	if err := Save(Path(dir, "running"), running); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxKeep+3; i++ {
		st := &State{ID: "done", Started: now.Add(-time.Duration(i+1) * time.Minute), Done: true,
			Outcome: &Outcome{Status: "success", Finished: now}}
		if err := Save(Path(dir, "done"), st); err != nil {
			t.Fatal(err)
		}
	}
	newer := &State{ID: "future", Started: now, Done: true, Outcome: &Outcome{Status: "success"}}
	newer.Version = formatVersion + 1
	if err := Save(Path(dir, "future"), newer); err != nil {
		t.Fatal(err)
	}
	Prune(dir, now)
	if _, err := os.Stat(Path(dir, "running")); err != nil {
		t.Fatal("Prune removed a running job")
	}
	if _, err := os.Stat(Path(dir, "future")); err != nil {
		t.Fatal("Prune removed a state written by a newer TwinPane")
	}
}

func TestNewIDIsSortableAndSafe(t *testing.T) {
	t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	a := NewID(t0, 1)
	b := NewID(t0.Add(time.Second), 1)
	if !(a < b) {
		t.Fatalf("ids do not sort by time: %q, %q", a, b)
	}
	for _, id := range []string{a, b, NewID(t0, 0)} {
		if strings.ContainsAny(id, `/\: *?"<>|`) {
			t.Fatalf("id is not a safe file name: %q", id)
		}
	}
}

// Launch starts a real process, hands it the state file, and the interface can
// read whatever that process leaves there. The "worker" is a script that
// behaves like one: it takes `--run-job FILE` and writes a finished outcome to
// FILE. (The worker's own behaviour is covered in-process by
// TestRunStateCompressesAndReports and TestRunStateStopsOnCancelRequest.)
func TestLaunchStartsAWorkerThatReports(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in worker is a shell script")
	}
	dir := t.TempDir()
	st := &State{ID: "job-fixed", Spec: compressSpec(t, dir), Started: time.Now()}
	// What the stand-in worker will write, prepared under its own name: the
	// script simply copies it over the file it was given.
	template := filepath.Join(dir, "template.json")
	ready := &State{
		ID: "job-fixed", Done: true, Started: st.Started, Updated: st.Started,
		Outcome: &Outcome{Status: "success", Summary: "Created out.tar (1 file)",
			Output: st.Spec.Dest, Files: 1, Bytes: 5, Size: 5, Finished: time.Now()},
	}
	if err := Save(template, ready); err != nil {
		t.Fatal(err)
	}
	worker := filepath.Join(dir, "worker.sh")
	body := "#!/bin/sh\n" +
		"case \"$1\" in --run-job) ;; *) exit 2 ;; esac\n" +
		"cat \"" + template + "\" > \"$2\"\n"
	if err := os.WriteFile(worker, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := executable
	executable = func() (string, error) { return worker, nil }
	t.Cleanup(func() { executable = orig })

	path, err := Launch(dir, st)
	if err != nil {
		t.Fatalf("the worker did not start: %v", err)
	}
	if path != Path(dir, "job-fixed") {
		t.Fatalf("Launch chose another file than the caller's id: %s", path)
	}
	if got, err := Load(path); err != nil || got.Done {
		t.Fatalf("the state file is not the running job's: %+v (%v)", got, err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		got, err := Load(path)
		if err == nil && got.Done {
			if got.Outcome == nil || !strings.Contains(got.Outcome.Summary, "Created") {
				t.Fatalf("the outcome the worker wrote was not read back: %+v", got.Outcome)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the worker did not report within the deadline (state %+v, err %v)", got, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
