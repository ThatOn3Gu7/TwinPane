package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ThatOn3Gu7/TwinPane/internal/fsys"
	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
	"github.com/ThatOn3Gu7/TwinPane/internal/panel"
	"github.com/ThatOn3Gu7/TwinPane/internal/video"
)

// The video dialog (V, or "Video…" in the context menu) re-encodes video
// files with an installed FFmpeg program. It is laid out like the compress
// dialog — selector rows above a file-name field — and only ever appears for
// video files: the key is refused with a reason for anything else.
//
//	Mode    ◂ Shrink (re-encode) ▸     ↑↓        (Shrink / Repackage)
//	Quality ◂ balanced ▸               PgUp/PgDn (Shrink only)
//	Size    ◂ keep original ▸          Ctrl+↑↓   (Shrink only)
//	Video file: [/source/movie.small.mp4]
//
// The output is never one of the sources, and an existing file is not
// replaced without asking. The job reports through the same progress window
// and task list as compression.

// videoState is the state of an open video dialog.
type videoState struct {
	cap     video.Capability
	sources []string
	mode    video.Mode
	outDir  string
	auto    string     // the path value set automatically
	info    video.Info // probe of the first source, when ffprobe is there
	single  bool       // exactly one file selected
	bitrate int64      // source bitrate, for the Repackage note
	haveRun bool       // at least one job this session
}

// videoTargets returns the video files the action would work on, plus a
// refusal message when the selection has anything else in it.
func (a *App) videoTargets() ([]string, string) {
	p := a.ActivePanel()
	if a.refuseInArchive("Converting video inside an archive") {
		return nil, ""
	}
	targets := p.Targets()
	if len(targets) == 0 {
		return nil, "nothing to convert: put the cursor on a video file or mark files with Space"
	}
	var files []string
	for _, t := range targets {
		if t.IsDir || !t.Mode.IsRegular() {
			return nil, "video conversion works on files: " + t.Name + " is not a regular file"
		}
		if !video.HasVideoExt(t.Name) {
			return nil, t.Name + " is not a video file (TwinPane recognises " + strings.Join(videoExtList(), ", ") + ")"
		}
		files = append(files, t.Path)
	}
	return files, ""
}

func videoExtList() []string {
	out := make([]string, len(video.VideoExts))
	for i, e := range video.VideoExts {
		out[i] = e
	}
	return out
}

// beginVideo opens the video dialog for the selection.
func (a *App) beginVideo() tea.Cmd {
	files, refusal := a.videoTargets()
	if refusal != "" {
		a.noteStatus(lvlErr, refusal)
		return nil
	}
	cap := a.ffmpegCap()
	if !cap.Available {
		a.noteStatus(lvlErr, cap.Reason)
		return nil
	}
	p := a.ActivePanel()
	st := &videoState{
		cap: cap, sources: files, outDir: p.Path(),
		single: len(files) == 1,
		mode:   video.Shrink,
	}
	if a.lastVideoMode == video.Repackage && st.single {
		st.mode = video.Repackage
	}
	if !st.single {
		// Repackaging copies one file's streams; several files are always
		// re-encoded, each on its own.
		st.mode = video.Shrink
	}
	// The probe is quick (milliseconds) but still worth doing here: it names
	// the source in the dialog and gives the summary a denominator.
	if st.single {
		st.info = a.probeVideo(cap, files[0])
	}

	d := &dialog{kind: dlgVideo, title: "Video " + describeVideoTitle(st)}
	body := []dline{text("Convert:"), path(filepath.Base(files[0]))}
	if st.info.Known() {
		body = append(body, hint("Source: "+videoDescribe(st.info)+" · "+fsys.HumanSize(fileSizeOf(files[0]))))
	}
	if !st.single {
		body = append(body, hint(fmt.Sprintf("%d videos are converted separately — one output file each, in the folder of each source.", len(files))))
	}
	if cap.Probe == "" {
		body = append(body, hint("ffprobe was not found: progress is shown without a percentage."))
	}
	body = append(body, hint("The original is never changed: the result is a new file, published only when FFmpeg finishes."))
	d.body = body

	st.auto = filepath.Join(st.outDir, video.SuggestName(filepath.Base(files[0]), st.mode))
	d.input = a.newInput(st.auto)
	d.inputLabel = "Video file:"
	d.selectors = []*selector{
		{
			label: "Mode",
			value: func() string {
				if st.mode == video.Repackage {
					return "Repackage (no re-encode)"
				}
				return "Shrink (re-encode)"
			},
			note: func() (string, bool) {
				if st.mode == video.Repackage {
					if !st.single {
						return "repackaging works on one file at a time", true
					}
					return "stream copy: same picture and sound, a new MP4 container with its index first", false
				}
				return "H.264 video and AAC audio; the quality row decides how small it gets", false
			},
			prev: func(a *App) { a.videoMode(d, st, -1) },
			next: func(a *App) { a.videoMode(d, st, +1) },
			keys: [2]string{"up", "down"},
			help: "↑↓",
			hint: "mode",
		},
		{
			label: "Quality",
			value: func() string {
				if !st.shrinks() {
					return "— (repackaging copies the picture as it is)"
				}
				q := video.Qualities[video.QualityIndex(a.videoQuality)]
				return q.Name
			},
			note: func() (string, bool) {
				if !st.shrinks() {
					return "", false
				}
				return video.Qualities[video.QualityIndex(a.videoQuality)].About, false
			},
			prev: func(a *App) { a.videoStepQuality(-1) },
			next: func(a *App) { a.videoStepQuality(+1) },
			keys: [2]string{"pgup", "pgdown"},
			help: "PgUp/PgDn",
			hint: "quality",
		},
		{
			label: "Size",
			value: func() string {
				if !st.shrinks() {
					return "—"
				}
				w := video.ScaleChoices[video.ChoiceIndex(a.videoWidth)]
				if w.Value == 0 {
					return "keep original"
				}
				return w.Name
			},
			note: func() (string, bool) {
				if !st.shrinks() {
					return "", false
				}
				return "never enlarges a smaller video; the other side keeps its ratio", false
			},
			prev: func(a *App) { a.videoStepWidth(-1) },
			next: func(a *App) { a.videoStepWidth(+1) },
			keys: [2]string{"ctrl+up", "ctrl+down"},
			help: "Ctrl+↑↓",
			hint: "size",
		},
	}
	d.footer = "Enter start · Esc cancel · ↑↓ mode · PgUp/PgDn quality · Ctrl+↑↓ size"

	srcIdx := a.active
	d.onSubmit = func(a *App, v string) tea.Cmd {
		out, err := resolveUserPath(v, p.Path())
		if err != nil {
			a.dialog.errLine = err.Error()
			return nil
		}
		base := filepath.Base(out)
		if base == "." || base == string(filepath.Separator) || base == "" {
			a.dialog.errLine = "enter a file name"
			return nil
		}
		if !strings.EqualFold(filepath.Ext(base), ".mp4") {
			a.dialog.errLine = "the result must end in .mp4"
			return nil
		}
		if err := ops.ValidateName(base); err != nil {
			a.dialog.errLine = errText(err)
			return nil
		}
		for _, s := range st.sources {
			if filepath.Clean(s) == filepath.Clean(out) {
				a.dialog.errLine = "the result cannot replace the video being converted"
				return nil
			}
		}
		if st.mode == video.Repackage && !st.single {
			a.dialog.errLine = "repackaging works on one file at a time"
			return nil
		}
		if !st.single {
			// Several files are one job each (batch): the typed name is the
			// name of the first result and the rest follow its pattern, so
			// the user still says what the files are called.
			a.lastVideoMode = st.mode
			a.savePrefs(false)
			a.dialog = nil
			return a.startVideoBatch(srcIdx, st, out)
		}
		req := video.Request{
			Mode: st.mode, Sources: st.sources, Output: out,
			Quality: a.videoQuality, Width: a.videoWidth,
			Tool: st.cap.Tool, Probe: st.cap.Probe, Version: st.cap.Version,
		}
		a.lastVideoMode = st.mode
		a.savePrefs(false) // remember the mode, quality and size
		if fi, err := os.Lstat(out); err == nil {
			if fi.IsDir() {
				a.dialog.errLine = "a folder with that name exists"
				return nil
			}
			a.videoOverwriteDialog(srcIdx, req, fi.Size())
			return nil
		}
		a.dialog = nil
		return a.startVideo(srcIdx, req, st.cap.Version)
	}
	a.dialog = d
	return nil
}

// videoStepQuality moves the quality one step and stops at the ends: the
// row is a ladder from best to smallest, not a cycle.
func (a *App) videoStepQuality(delta int) {
	i := video.QualityIndex(a.videoQuality) + delta
	if i < 0 || i >= len(video.Qualities) {
		return
	}
	a.videoQuality = i
	a.savePrefs(false) // remembered for the next run
}

// videoStepWidth is the same for the size row.
func (a *App) videoStepWidth(delta int) {
	i := video.ChoiceIndex(a.videoWidth) + delta
	if i < 0 || i >= len(video.ScaleChoices) {
		return
	}
	a.videoWidth = i
	a.savePrefs(false)
}

// shrinks reports whether the quality and size rows apply.
func (st *videoState) shrinks() bool { return st.mode == video.Shrink }

func describeVideoTitle(st *videoState) string {
	if st.single {
		return "— " + filepath.Base(st.sources[0])
	}
	return fmt.Sprintf("%d videos, one file each", len(st.sources))
}

// probeVideo asks ffprobe about one file, without blocking for long.
func (a *App) probeVideo(cap video.Capability, source string) video.Info {
	return video.Probe(cap, source)
}

// fileSizeOf is the size shown next to the source's details.
func fileSizeOf(path string) int64 {
	if fi, err := os.Stat(path); err == nil {
		return fi.Size()
	}
	return 0
}

// videoDescribe is the short "1920x1080 · 1m30s · h264" form.
func videoDescribe(in video.Info) string { return video.Describe(in) }

// videoMode cycles the mode, keeping the file name in step.
func (a *App) videoMode(d *dialog, st *videoState, delta int) {
	before := st.mode
	if st.mode == video.Shrink {
		if !st.single {
			// only one mode applies to several files; say so instead of
			// silently doing nothing
			d.errLine = "several files are always re-encoded: repackaging copies one file's streams"
			return
		}
		st.mode = video.Repackage
	} else {
		st.mode = video.Shrink
	}
	if st.mode == before {
		return
	}
	a.savePrefs(false) // remember the mode for the next run
	d.errLine = ""
	v := d.input.Value()
	if v == st.auto {
		st.auto = filepath.Join(st.outDir, video.SuggestName(filepath.Base(st.sources[0]), st.mode))
		d.input = a.newInput(st.auto)
	}
}

// videoOverwriteDialog asks before replacing an existing file. Enter cancels.
func (a *App) videoOverwriteDialog(srcIdx int, req video.Request, size int64) {
	d := &dialog{kind: dlgVideoExists, title: fmt.Sprintf("%q already exists", filepath.Base(req.Output)), danger: true}
	d.body = []dline{path(req.Output), text("Existing file: " + fsys.HumanSize(size)), blank(),
		warn("Overwrite replaces it with the new MP4 (only once the new file is complete).")}
	d.buttons = []button{
		{label: "Cancel (Esc)", run: func(a *App) tea.Cmd {
			a.dialog = nil
			a.noteResult(lvlWarn, "conversion not started — nothing was changed",
				"Conversion not started", "Conversion not started — nothing was changed")
			return nil
		}},
		{label: "Overwrite (o)", key: "o", danger: true, run: func(a *App) tea.Cmd {
			a.dialog = nil
			req.Overwrite = true
			return a.startVideo(srcIdx, req, "")
		}},
	}
	d.onEsc = d.buttons[0].run
	a.dialog = d
}

// videoRequestFor builds the request for one source of a batch.
func (a *App) videoRequestFor(st *videoState, source, out string) video.Request {
	return video.Request{
		Mode: st.mode, Sources: []string{source}, Output: out,
		Quality: a.videoQuality, Width: a.videoWidth,
		Tool: st.cap.Tool, Probe: st.cap.Probe, Version: st.cap.Version,
	}
}

// videoBatchName is the result name of one batch item. The first keeps the
// name typed in the dialog; the others are named after their own source with
// the same suffix ("two.small.mp4"), and numbered only when that name is taken
// ("two.small-2.mp4"), like the copy engine numbers its duplicates. An existing
// file and one of the sources are never reused.
func videoBatchName(source, first string, index int, mode video.Mode, taken map[string]bool, sources []string) string {
	if index == 0 {
		taken[first] = true
		return first
	}
	dir := filepath.Dir(first)
	suffix := strings.TrimPrefix(video.SuggestName(source, mode),
		strings.TrimSuffix(filepath.Base(source), filepath.Ext(source)))
	stem := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
	for n := 1; ; n++ {
		name := stem + suffix
		if n > 1 {
			name = stem + "-" + strconv.Itoa(n) + suffix
		}
		full := filepath.Join(dir, name)
		if taken[full] || containsPath(sources, full) {
			continue
		}
		if _, err := os.Lstat(full); err == nil {
			continue // an existing file is never replaced
		}
		taken[full] = true
		return full
	}
}

func containsPath(paths []string, name string) bool {
	for _, p := range paths {
		if filepath.Clean(p) == filepath.Clean(name) {
			return true
		}
	}
	return false
}

// startVideoBatch converts several marked videos, one job each, at once: each
// has its own task, output and window, so one failure cannot take the others
// down and the user can watch one and leave the rest running.
func (a *App) startVideoBatch(srcIdx int, st *videoState, first string) tea.Cmd {
	taken := map[string]bool{}
	reqs := make([]video.Request, 0, len(st.sources))
	for i, src := range st.sources {
		reqs = append(reqs, a.videoRequestFor(st, src, videoBatchName(src, first, i, st.mode, taken, st.sources)))
	}
	return a.jobStartDialog(fmt.Sprintf("Converting %d videos", len(reqs)),
		fmt.Sprintf("%d videos are converted separately, one output file each.", len(reqs)),
		func(a *App, watch bool) tea.Cmd {
			var cmds []tea.Cmd
			for _, req := range reqs {
				cmds = append(cmds, a.launchVideo(srcIdx, req, st.cap.Version, watch))
			}
			return tea.Batch(cmds...)
		})
}

// startVideo runs one job and asks where its progress should be shown.
func (a *App) startVideo(srcIdx int, req video.Request, version string) tea.Cmd {
	title := "Shrinking video"
	if req.Mode == video.Repackage {
		title = "Repackaging video"
	}
	detail := "Converting " + filepath.Base(req.Sources[0]) + " to " + filepath.Base(req.Output) + "."
	return a.jobStartDialog(title, detail, func(a *App, watch bool) tea.Cmd {
		return a.launchVideo(srcIdx, req, version, watch)
	})
}

// launchVideo starts the FFmpeg job and, when the user chose to watch it,
// opens its progress window. The window can be left at any time; the job then
// keeps running in the task list (jobprogress.go).
func (a *App) launchVideo(srcIdx int, req video.Request, version string, watch bool) tea.Cmd {
	req.Sources = append([]string(nil), req.Sources...)
	title := "Shrinking video"
	if req.Mode == video.Repackage {
		title = "Repackaging video"
	}
	s, ctx := a.newSession(title, srcIdx, req.Sources)
	s.to = req.Output
	a.historyTouch(s)
	vp := &videoProgressState{
		id: s.id, req: req, version: version, started: s.started,
		progress: ops.Progress{Phase: "starting"},
	}
	a.videoJobs[s.id] = vp
	var pulse tea.Cmd
	if watch {
		a.videoProgress = vp
		a.dialog = &dialog{kind: dlgVideoProgress, width: 72}
		a.updateVideoDialog()
		pulse = a.videoPulse(s.id)
	}
	// A conversion runs in a detached worker: quitting TwinPane does not stop
	// it, and the next start reports how it ended (jobworker.go).
	// No listener for this session: the worker never posts to its channel
	// (jobworker.go), so waiting on one would leak a goroutine per job.
	if a.detachedEnabled() {
		if !a.startDetached(s, specForVideo(title, req), watch) {
			return nil
		}
		return tea.Batch(pulse, a.pollJobs(nil))
	}
	h := a.hooks(ctx, s)
	go func() {
		res := video.Run(ctx, req, h)
		s.events <- opVideoDoneMsg{s.id, res}
	}()
	if !watch {
		a.notifyBackground(s)
	}
	return tea.Batch(a.startCmds(s), pulse)
}

// finishVideo updates the window (if it is open), the task list and the
// notification.
func (a *App) finishVideo(s *opSession, res video.Result) tea.Cmd {
	if vp, ok := a.videoJobs[s.id]; ok {
		vp.finished, vp.finishedAt, vp.result = true, a.now(), res
		if vp.id == s.id {
			a.updateVideoDialog()
		}
	}
	focus := ""
	var cmd tea.Cmd
	if res.Created() {
		focus = filepath.Base(res.Output)
		cmd = a.refreshPanelsAt(filepath.Dir(res.Output), focus)
	}
	summary := res.Summary()
	details := []string{}
	if res.Fatal != nil {
		details = append(details, errText(res.Fatal))
	}
	for _, e := range res.Errors() {
		details = append(details, e.Error())
	}
	if res.CleanupErr != nil {
		details = append(details, "temporary output cleanup: "+errText(res.CleanupErr))
	}
	state := taskOutcome(res.Canceled, res.Fatal, len(details), res.Created())
	level := lvlErr
	switch {
	case res.Created() && len(details) == 0:
		level = lvlOK
	case res.Canceled:
		level = lvlWarn
	case res.Created():
		level = lvlWarn
	}
	s.hist.files = res.Done()
	s.hist.bytes = res.Size()
	s.hist.errors = details
	if res.Output != "" {
		s.hist.result = "wrote " + res.Output
	}
	body := []string{}
	if res.Output != "" {
		body = append(body, "→ "+fsys.SanitizeName(res.Output))
	}
	body = append(body, detailsBody(details)...)
	failed := res.Fatal != nil || len(details) > 0
	a.taskResult(s, level, operationHeading("Video", failed, res.Canceled, res.Created() && (failed || res.Canceled)), summary, body...)
	a.setStatusRow("", lvlInfo)
	a.finishTask(s, state, summary, details...)
	return cmd
}

// handleVideoDone receives the job's result on the session's event channel.
func (a *App) handleVideoDone(msg opVideoDoneMsg) tea.Cmd {
	s := a.tasks.get(msg.id)
	if s == nil {
		return nil
	}
	return a.finishVideo(s, msg.res)
}

// allVideos reports whether every target is a video file, which is what the
// batch conversion needs.
func allVideos(targets []fsys.Entry) bool {
	if len(targets) == 0 {
		return false
	}
	for _, t := range targets {
		if t.IsDir || !t.Mode.IsRegular() || !video.HasVideoExt(t.Name) {
			return false
		}
	}
	return true
}

// selectedAllVideos is the same question for the panel's marked set.
func (a *App) selectedAllVideos(p *panel.Panel) bool {
	if p.SelectionCount() == 0 {
		return false
	}
	return allVideos(p.Selection())
}
