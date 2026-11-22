package video

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ThatOn3Gu7/TwinPane/internal/fsys"
	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
	"github.com/ThatOn3Gu7/TwinPane/internal/proc"
)

// FFmpeg is started directly (proc.Start: no shell, so file names are never
// interpreted) with
//
//	ffmpeg -nostdin -hide_banner -loglevel error -progress pipe:1
//	       -stats_period 0.3 -y -i SRC [encoding switches] -movflags +faststart OUT
//
// -nostdin keeps FFmpeg from reading the terminal (TwinPane owns it), -y is
// safe because OUT is a fresh temporary file, and -movflags +faststart puts
// the index first so the result can play before it is fully downloaded.
// -progress pipe:1 prints "out_time_ms=…" lines that drive the progress bar.

// Info is what ffprobe said about a source.
type Info struct {
	Width, Height int
	Duration      time.Duration
	VideoCodec    string
	AudioCodec    string
	// VideoBitrate is the source's bitrate in bits/s (0 when unknown).
	VideoBitrate int64
}

// Known reports whether the probe produced anything usable.
func (i Info) Known() bool { return i.Duration > 0 || i.Width > 0 }

var versionRE = regexp.MustCompile(`ffmpeg version (\S+)`)

// probeVersion asks the program for its version (one short run, cached by the
// caller's Capability).
func probeVersion(tool string) string {
	out, err := runCapture(tool, []string{"-version"}, 5*time.Second)
	if err != nil {
		return ""
	}
	if m := versionRE.FindStringSubmatch(out); m != nil {
		return strings.TrimSuffix(m[1], ",")
	}
	return ""
}

// runCapture runs a program with its output collected (version and probe runs
// only; they finish in milliseconds).
func runCapture(path string, args []string, timeout time.Duration) (string, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return "", err
	}
	child, err := proc.Start(proc.Spec{Path: path, Args: append([]string{path}, args...), Files: []*os.File{nil, w, w}, Sys: proc.NewGroup()})
	w.Close()
	if err != nil {
		r.Close()
		return "", err
	}
	var buf strings.Builder
	done := make(chan struct{})
	go func() {
		io.Copy(&limitWriter{w: &buf, left: 64 << 10}, r)
		io.Copy(io.Discard, r)
		r.Close()
		close(done)
	}()
	timer := time.AfterFunc(timeout, func() { child.KillGroup() })
	_, werr := child.Wait()
	timer.Stop()
	// A helper that inherited the pipe keeps it open past the exit; do not
	// wait for an EOF that may never come.
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		r.Close()
		<-done
	}
	return buf.String(), werr
}

// limitWriter keeps the first left bytes, then discards the rest.
type limitWriter struct {
	w    io.Writer
	left int64
}

func (l *limitWriter) Write(p []byte) (int, error) {
	n := len(p)
	if l.left <= 0 {
		return n, nil
	}
	if int64(len(p)) > l.left {
		p = p[:l.left]
	}
	l.left -= int64(len(p))
	if _, err := l.w.Write(p); err != nil {
		return 0, err
	}
	return n, nil
}

// probeInfo reads the source's size, duration and codecs with ffprobe. A
// missing ffprobe is not an error: the job runs anyway, without a known
// denominator for the progress bar.
func probeInfo(req Request, source string) Info {
	if req.Probe == "" {
		return Info{}
	}
	out, err := runCapture(req.Probe, []string{
		"-v", "error", "-show_entries",
		"format=duration:stream=codec_type,codec_name,width,height,bit_rate",
		"-of", "default=noprint_wrappers=1", source,
	}, 15*time.Second)
	if err != nil && out == "" {
		return Info{}
	}
	var in Info
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "duration":
			if secs, err := strconv.ParseFloat(v, 64); err == nil && secs > 0 {
				in.Duration = time.Duration(secs * float64(time.Second))
			}
		case "width":
			in.Width, _ = strconv.Atoi(v)
		case "height":
			in.Height, _ = strconv.Atoi(v)
		case "codec_name":
			// The first codec_name is the video stream, the second audio:
			// the -show_entries order is stream order, and video is first in
			// every file FFmpeg reports. Switch on what the next type says.
			if in.VideoCodec == "" {
				in.VideoCodec = v
			} else if in.AudioCodec == "" {
				in.AudioCodec = v
			}
		case "codec_type":
			if v == "audio" && in.AudioCodec == "" {
				// nothing else to learn from this stream
			}
		case "bit_rate":
			if in.VideoBitrate == 0 {
				in.VideoBitrate, _ = strconv.ParseInt(v, 10, 64)
			}
		}
	}
	return in
}

// args builds the FFmpeg argument list for one source.
func args(req Request, source, out string, in Info) []string {
	a := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-progress", "pipe:1", "-stats_period", "0.3", "-y", "-i", source}
	switch req.Mode {
	case Repackage:
		a = append(a, "-map", "0", "-c", "copy", "-movflags", "+faststart")
	default:
		q := Qualities[QualityIndex(req.Quality)]
		scale := ScaleChoices[ChoiceIndex(req.Width)]
		a = append(a, "-map", "0:v:0", "-map", "0:a?",
			"-c:v", "libx264", "-preset", "medium", "-crf", strconv.Itoa(q.Value),
			"-pix_fmt", "yuv420p", "-profile:v", "high")
		if scale.Value > 0 {
			// Never enlarge: the longest side is capped, the other keeps the
			// source's ratio, and both are forced even (H.264 requires it).
			a = append(a, "-vf", fmt.Sprintf(
				"scale=w='min(%d,iw)':h='min(%d,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2",
				scale.Value, scale.Value))
		}
		a = append(a, "-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart")
	}
	return append(a, "-f", "mp4", out)
}

// Run performs the job. Progress is reported through hooks.Progress in the
// same phases the archive codec uses ("scanning", "compressing") so the
// existing progress dialog renders it unchanged.
func Run(ctx context.Context, req Request, hooks ops.Hooks) Result {
	start := time.Now()
	res := Result{Mode: req.Mode, Output: req.Output}
	defer func() { res.Elapsed = time.Since(start) }()
	if err := validate(req); err != nil {
		res.Fatal = err
		return res
	}
	if req.Tool == "" || !filepath.IsAbs(req.Tool) {
		res.Fatal = errors.New("FFmpeg was not found — install it (pkg install ffmpeg) or set its path in Settings → Video")
		return res
	}
	res.ToolVersion = req.Version

	outDir := filepath.Dir(req.Output)
	if err := checkWritable(outDir); err != nil {
		res.Fatal = err
		return res
	}

	// Probe everything first: the sizes and durations drive the progress bar
	// and the summary, and finding an unreadable file happens before any work.
	var total int64
	for _, src := range req.Sources {
		fi, err := os.Stat(src)
		if err != nil {
			res.Fatal = fmt.Errorf("cannot read %s: %w", filepath.Base(src), err)
			return res
		}
		fr := FileResult{Source: src, InSize: fi.Size()}
		fr.Info = probeInfo(req, src)
		res.Files = append(res.Files, fr)
		total += fi.Size()
	}

	tmp, err := tempOutput(outDir, req.Output)
	if err != nil {
		res.Fatal = err
		return res
	}
	defer func() {
		// The temporary file never survives a job, published or not.
		if err := os.Remove(tmp); err != nil && !os.IsNotExist(err) {
			res.CleanupErr = fmt.Errorf("could not remove temporary output %s: %w", tmp, err)
		}
	}()

	// Several sources are joined into one file (concat demuxer) for Shrink;
	// Repackage takes exactly one.
	if len(req.Sources) > 1 {
		joined, cleanup, err := concatList(req.Sources, outDir)
		if err != nil {
			res.Fatal = err
			return res
		}
		defer cleanup()
		req.Sources = []string{joined}
	}

	rep := &reporter{hooks: hooks, total: total}
	rep.report("scanning", 0, "")
	p := ops.Progress{Phase: "compressing", TotalBytes: total, ByteOnly: true, TotalItems: len(res.Files)}
	if hooks.Progress != nil {
		hooks.Progress(p)
	}
	done, canceled, err := runFFmpeg(ctx, req, req.Sources[0], tmp, rep, res.Files[0].Info)
	if ctx.Err() != nil || canceled {
		res.Canceled = true
		rep.report("compressing", done, "")
		return res
	}
	if err != nil {
		res.Fatal = err
		return res
	}
	if fi, statErr := os.Stat(tmp); statErr == nil {
		res.Files[0].Size = fi.Size()
	}
	if err := ops.PlaceFile(tmp, req.Output, req.Overwrite); err != nil {
		if errors.Is(err, os.ErrExist) {
			err = fmt.Errorf("%s %w (created meanwhile): nothing was overwritten", filepath.Base(req.Output), ErrExists)
		}
		res.Fatal = err
		return res
	}
	res.Output = req.Output
	res.Files[0].Output = req.Output
	rep.report("compressing", total, "")
	return res
}

// validate checks the request before anything is started.
func validate(req Request) error {
	if len(req.Sources) == 0 {
		return errors.New("no video selected")
	}
	if !filepath.IsAbs(req.Output) {
		return fmt.Errorf("%q is not an absolute path", req.Output)
	}
	if req.Mode != Shrink && req.Mode != Repackage {
		return fmt.Errorf("unknown mode %q", req.Mode)
	}
	clean := filepath.Clean(req.Output)
	if !strings.EqualFold(filepath.Ext(clean), req.Mode.outputExt()) {
		return fmt.Errorf("%q must end in %s", filepath.Base(clean), req.Mode.outputExt())
	}
	if err := ops.ValidateName(filepath.Base(clean)); err != nil {
		return err
	}
	for _, s := range req.Sources {
		if !filepath.IsAbs(s) {
			return fmt.Errorf("%q is not an absolute path", s)
		}
		if filepath.Clean(s) == clean {
			return errors.New("the output cannot be one of the source files")
		}
	}
	if req.Mode == Repackage && len(req.Sources) != 1 {
		return fmt.Errorf("repackaging takes one file at a time (%d given)", len(req.Sources))
	}
	return nil
}

// checkWritable fails early when the destination folder cannot be written.
func checkWritable(dir string) error {
	f, err := os.CreateTemp(dir, ops.TempPrefix+"probe-*")
	if err != nil {
		return fmt.Errorf("cannot write in %s: %w", dir, unwrapPath(err))
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return nil
}

// tempOutput reserves a temporary name next to the destination, so publishing
// is a rename on the same filesystem.
func tempOutput(dir, out string) (string, error) {
	f, err := os.CreateTemp(dir, ops.TempPrefix+filepath.Base(out)+"-*")
	if err != nil {
		return "", fmt.Errorf("cannot write in %s: %w", dir, unwrapPath(err))
	}
	name := f.Name()
	f.Close()
	return name, nil
}

// unwrapPath reports the useful part of a filesystem error.
func unwrapPath(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// concatList writes a concat demuxer list for several sources and returns its
// path plus a cleanup function. FFmpeg's concat demuxer needs the paths in a
// file, with single quotes escaped.
func concatList(sources []string, dir string) (string, func(), error) {
	f, err := os.CreateTemp(dir, ops.TempPrefix+"concat-*.txt")
	if err != nil {
		return "", nil, fmt.Errorf("cannot write in %s: %w", dir, unwrapPath(err))
	}
	name := f.Name()
	w := bufio.NewWriter(f)
	for _, s := range sources {
		abs, err := filepath.Abs(s)
		if err != nil {
			f.Close()
			os.Remove(name)
			return "", nil, err
		}
		fmt.Fprintf(w, "file '%s'\n", strings.ReplaceAll(abs, "'", `'\''`))
	}
	if err := w.Flush(); err != nil {
		f.Close()
		os.Remove(name)
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		os.Remove(name)
		return "", nil, err
	}
	return name, func() { os.Remove(name) }, nil
}

// reporter throttles progress reports the way the archive codec does.
type reporter struct {
	mu    sync.Mutex
	hooks ops.Hooks
	total int64
	last  time.Time
}

func (r *reporter) report(phase string, done int64, current string) {
	if r.hooks.Progress == nil {
		return
	}
	r.mu.Lock()
	now := time.Now()
	if phase == "compressing" && now.Sub(r.last) < 100*time.Millisecond && done < r.total {
		r.mu.Unlock()
		return
	}
	r.last = now
	r.mu.Unlock()
	if done > r.total && r.total > 0 {
		done = r.total
	}
	r.hooks.Progress(ops.Progress{Phase: phase, DoneBytes: done, TotalBytes: r.total, ByteOnly: true, Current: current})
}

var outTimeRE = regexp.MustCompile(`out_time_ms=(\d+)`)

// runFFmpeg runs one FFmpeg job to tmp, reporting progress by the fraction of
// the source's duration already written (the size is not known in advance;
// the duration is, and it moves linearly).
func runFFmpeg(ctx context.Context, req Request, source, tmp string, rep *reporter, in Info) (int64, bool, error) {
	arg := args(req, source, tmp, in)
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		return 0, false, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		stdoutR.Close()
		stdoutW.Close()
		return 0, false, err
	}
	child, err := proc.Start(proc.Spec{
		Path:  req.Tool,
		Args:  append([]string{req.Tool}, arg...),
		Env:   ffEnv(),
		Files: []*os.File{nil, stdoutW, stderrW},
		Sys:   proc.NewGroup(),
	})
	stdoutW.Close()
	stderrW.Close()
	if err != nil {
		stdoutR.Close()
		stderrR.Close()
		return 0, false, fmt.Errorf("cannot start %s: %w", filepath.Base(req.Tool), err)
	}

	var progress int64
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		sc := bufio.NewScanner(stdoutR)
		sc.Buffer(make([]byte, 4096), 64<<10)
		for sc.Scan() {
			m := outTimeRE.FindStringSubmatch(sc.Text())
			if m == nil {
				continue
			}
			us, _ := strconv.ParseInt(m[1], 10, 64)
			if us <= 0 {
				continue
			}
			progress = us * 1000 // out_time_ms is microseconds despite its name
			done := int64(0)
			if in.Duration > 0 && rep.total > 0 {
				done = int64(float64(rep.total) * min(1, float64(progress)/float64(in.Duration)))
			}
			rep.report("compressing", done, "")
		}
		stdoutR.Close()
	}()
	stderrDone := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(stderrR, 64<<10))
		io.Copy(io.Discard, stderrR)
		stderrR.Close()
		stderrDone <- string(b)
	}()

	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			child.KillGroup()
		case <-stop:
		}
	}()
	st, werr := child.Wait()
	close(stop)
	var stderr string
	select {
	case stderr = <-stderrDone:
	case <-time.After(2 * time.Second):
		// a helper that inherited the pipe keeps it open past the exit
		stderrR.Close()
	}
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		stdoutR.Close()
		<-readDone
	}

	if ctx.Err() != nil {
		return progress, true, nil
	}
	if werr != nil {
		return progress, false, werr
	}
	if !st.Success() {
		msg := lastLine(stderr)
		if msg == "" {
			msg = st.String()
		}
		return progress, false, fmt.Errorf("ffmpeg failed (%s): %s", st, msg)
	}
	if _, err := os.Stat(tmp); err != nil {
		return progress, false, fmt.Errorf("ffmpeg did not write the file: %s", lastLine(stderr))
	}
	return progress, false, nil
}

// lastLine returns the last non-empty line of FFmpeg's error output, which is
// the line that says what went wrong.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

// ffEnv keeps FFmpeg's messages in one language and its output unstyled.
func ffEnv() []string {
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "LC_ALL=") || strings.HasPrefix(kv, "LANG=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "LC_ALL=C.UTF-8", "AV_LOG_FORCE_NOCOLOR=1")
}

// describeInfo is the short form of what the probe found, for the dialog.
func describeInfo(in Info) string {
	if !in.Known() {
		return ""
	}
	var parts []string
	if in.Width > 0 && in.Height > 0 {
		parts = append(parts, fmt.Sprintf("%dx%d", in.Width, in.Height))
	}
	if in.Duration > 0 {
		parts = append(parts, in.Duration.Round(time.Second).String())
	}
	if in.VideoCodec != "" {
		parts = append(parts, in.VideoCodec)
	}
	return strings.Join(parts, " · ")
}

// SizeText is the size of one file as the summary shows it.
func SizeText(n int64) string { return fsys.HumanSize(n) }
