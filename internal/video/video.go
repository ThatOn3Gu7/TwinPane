// Package video re-encodes and repackages video files with an installed
// FFmpeg program (ffmpeg, with ffprobe for the source's format).
//
// Nothing here is part of the binary's own codecs: FFmpeg is started directly
// (proc.Start, no shell, so names are never interpreted) and its output is
// parsed for progress. The package knows nothing about the user interface:
// callers detect what is available (Detect), check it against a selection
// (Capability.Check) and run a job (Run), which reports through ops.Hooks.
//
// Two jobs are offered:
//
//   - Shrink re-encodes with a chosen quality and an optional smaller width,
//     producing a much smaller file. It is lossy: the picture is re-encoded.
//   - Repackage remuxes the existing streams into an MP4 without re-encoding
//     (stream copy), adding the faststart index so the file can play while it
//     downloads. The picture is untouched; only the container changes.
//
// A job never writes over its source: the output is a new file in the panel's
// folder (or one asked for by name), written as a temporary file in the same
// folder and renamed when FFmpeg finished successfully — the same rule the
// copy engine follows. Cancelling removes the temporary file and leaves any
// existing destination alone.
package video

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ThatOn3Gu7/TwinPane/internal/fsys"
	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
)

// ErrExists is returned when the output exists and replacing it was not
// authorised.
var ErrExists = errors.New("the output file already exists")

// Mode is what a job does to the picture.
type Mode string

const (
	// Shrink re-encodes to H.264/AAC at a chosen quality and width.
	Shrink Mode = "shrink"
	// Repackage copies the streams into MP4 without re-encoding.
	Repackage Mode = "repackage"
)

// Shrink is the quality ladder for Mode Shrink. Value is the CRF handed to
// x264; Width is the longest side the output may have (0 keeps the source's).
type Quality struct {
	Name  string // shown to the user
	Value int    // x264 -crf value
	About string
}

// Qualities are the steps offered, best picture first.
var Qualities = []Quality{
	{"highest", 20, "looks the same, the largest of the three"},
	{"balanced", 23, "the default: hard to tell apart, much smaller"},
	{"smallest", 28, "visibly softer, smallest file"},
}

// QualityIndex returns a valid index for i (1 when out of range).
func QualityIndex(i int) int {
	if i < 0 || i >= len(Qualities) {
		return 1
	}
	return i
}

// Widths are the scale choices for Mode Shrink. Value 0 keeps the source's
// size; anything else limits the longest side.
type Width struct {
	Name  string
	Value int
}

// ScaleChoices are offered in the dialog.
var ScaleChoices = []Width{
	{"keep original", 0},
	{"1080 wide", 1920},
	{"720 wide", 1280},
	{"480 wide", 854},
}

// ChoiceIndex returns a valid index for i (0 when out of range).
func ChoiceIndex(i int) int {
	if i < 0 || i >= len(ScaleChoices) {
		return 0
	}
	return i
}

// VideoExts are the file extensions TwinPane treats as video.
var VideoExts = []string{
	".mp4", ".m4v", ".mov", ".mkv", ".webm", ".avi", ".wmv", ".flv",
	".mpg", ".mpeg", ".m2ts", ".mts", ".ts", ".3gp", ".ogv", ".rmvb",
}

// HasVideoExt reports whether name ends in a known video extension.
func HasVideoExt(name string) bool {
	n := strings.ToLower(name)
	for _, e := range VideoExts {
		if strings.HasSuffix(n, e) && len(n) > len(e) {
			return true
		}
	}
	return false
}

// Capability is what Detect found, and whether it can be used.
type Capability struct {
	Available bool
	Tool      string // absolute path of ffmpeg
	Probe     string // absolute path of ffprobe ("" when missing)
	Version   string // e.g. "6.1.1", for the dialog's note
	Reason    string // why it is unavailable
}

// External reports whether the job needs an installed program (always true).
func (c Capability) External() bool { return true }

// Backend names the program in one word for the dialog.
func (c Capability) Backend() string { return "ffmpeg" }

// Tools are the names looked up, in order of preference.
var Tools = []string{"ffmpeg"}
var probeTools = []string{"ffprobe"}

// Detect looks for FFmpeg. A custom path (from the settings) is used when it
// is set and executable; otherwise every name in Tools is tried on $PATH.
func Detect(lookPath func(string) (string, error), custom string) Capability {
	tool := ""
	if custom = strings.TrimSpace(custom); custom != "" {
		if p, err := lookPath(custom); err == nil {
			tool = p
		} else {
			c := Capability{Reason: fmt.Sprintf("%q was not found or is not executable — check the FFmpeg path in Settings → Video", custom)}
			c.Probe = ""
			c.Version = ""
			return c
		}
	}
	if tool == "" {
		for _, name := range Tools {
			if p, err := lookPath(name); err == nil {
				tool = p
				break
			}
		}
	}
	if tool == "" {
		return Capability{Reason: "FFmpeg is not installed: run `pkg install ffmpeg` in Termux, or install ffmpeg with your package manager"}
	}
	c := Capability{Available: true, Tool: tool}
	for _, name := range probeTools {
		if p, err := lookPath(name); err == nil {
			c.Probe = p
			break
		}
	}
	c.Version = probeVersion(tool)
	return c
}

// Check reports whether the capability can handle a selection of n files.
func (c Capability) Check(files int) error {
	switch {
	case !c.Available:
		return errors.New(c.Reason)
	case files == 0:
		return errors.New("choose a video first")
	}
	return nil
}

// Request describes one job.
type Request struct {
	Mode    Mode
	Sources []string // absolute paths of the video files, in order
	Output  string   // absolute path of the single output file
	// Overwrite replaces an existing Output (an explicit user decision).
	Overwrite bool
	// Quality indexes Qualities and Width indexes ScaleChoices (Shrink only).
	Quality int
	Width   int
	// Tool and Probe are the Capability's programs; Version is the version
	// Detect already read, so a job never runs the program twice.
	Tool    string
	Probe   string
	Version string
}

// FileResult is the outcome for one source.
type FileResult struct {
	Source string
	Output string
	InSize int64 // the source's size
	Size   int64 // the file written
	Err    error // why this one did not happen
	// Info is what the probe said about the source (Shrink/Repackage).
	Info Info
	// Note is a short remark for the summary (e.g. "already small").
	Note string
}

// Result summarises a finished job.
type Result struct {
	Mode        Mode
	Output      string // the file written ("" when nothing was)
	Files       []FileResult
	Canceled    bool
	Fatal       error
	Elapsed     time.Duration
	ToolVersion string
	// CleanupErr is a temporary file that could not be removed.
	CleanupErr error
}

// Created reports whether the output file was written.
func (r Result) Created() bool { return !r.Canceled && r.Fatal == nil && r.Output != "" }

// Done reports how many sources produced a file.
func (r Result) Done() int {
	n := 0
	for _, f := range r.Files {
		if f.Err == nil && f.Size > 0 {
			n++
		}
	}
	return n
}

// InSize is the total size of the sources.
func (r Result) InSize() int64 {
	var n int64
	for _, f := range r.Files {
		n += f.InSize
	}
	return n
}

// Size is the size of the output.
func (r Result) Size() int64 {
	if r.Output == "" {
		return 0
	}
	if len(r.Files) == 1 && r.Files[0].Size > 0 {
		return r.Files[0].Size
	}
	return 0
}

// Errors are the per-file failures.
func (r Result) Errors() []ops.ItemError {
	var out []ops.ItemError
	for _, f := range r.Files {
		if f.Err != nil {
			out = append(out, ops.ItemError{Path: f.Source, Op: "convert", Err: f.Err})
		}
	}
	return out
}

// Summary returns the one line the notification leads with.
func (r Result) Summary() string {
	in, out := r.InSize(), r.Size()
	switch {
	case r.Fatal != nil:
		return "Video not converted: " + r.Fatal.Error()
	case r.Canceled:
		return "Video conversion cancelled — no file was written"
	}
	name := filepath.Base(r.Output)
	if r.Mode == Repackage {
		return fmt.Sprintf("Repackaged %s (%s)", name, fsys.HumanSize(out))
	}
	saved := ""
	if in > 0 && out > 0 && out < in {
		saved = fmt.Sprintf(" · %d%% smaller", 100-(out*100/in))
	}
	return fmt.Sprintf("Compressed %s (%s → %s%s)", name, fsys.HumanSize(in), fsys.HumanSize(out), saved)
}

// HumanBytes is ops' size formatting, kept local so a caller has one import.
func humanBytes(n int64) string { return fsys.HumanSize(n) }

// outputExt is the extension a job writes.
func (m Mode) outputExt() string { return ".mp4" }

// SuggestName is the default output file name for one source.
func SuggestName(source string, mode Mode) string {
	base := filepath.Base(source)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	switch mode {
	case Repackage:
		return stem + ".mp4"
	default:
		return stem + ".small" + mode.outputExt()
	}
}

// Probe asks ffprobe about one source through cap. It is exported so the
// dialog can show the source's size, duration and codec before converting.
func Probe(cap Capability, source string) Info {
	return probeInfo(Request{Probe: cap.Probe}, source)
}

// Describe is the short "1920x1080 · 1m30s · h264" form of an Info.
func Describe(in Info) string { return describeInfo(in) }

// ModeName is the user-facing name of a mode.
func ModeName(m Mode) string {
	if m == Repackage {
		return "repackage (no re-encode)"
	}
	return "shrink (re-encode)"
}
