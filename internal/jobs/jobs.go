// Package jobs runs TwinPane's long jobs (video conversions and archive
// compression) in a process of their own, so that quitting the interface does
// not stop them.
//
// # Why a separate process
//
// A background task used to be a goroutine of the interface. That is cheap and
// cancellable, but it dies with the process: closing the terminal, a ^C at the
// wrong moment or a crash lost the work mid-flight, with no record of what had
// happened. A long job is now executed by a second, detached TwinPane process
// (`twinpane --run-job STATE`), started in its own session with no terminal
// attached. It owns no screen and asks no questions, so the interface can exit
// at any time and the work goes on. Its only job besides the work itself is to
// keep one small JSON file up to date.
//
// # The state file
//
// Every job has a state file in the jobs folder of TwinPane's configuration
// directory (<config>/jobs/<id>.json). It carries:
//
//   - the Spec: what to do (the same requests the interface builds today);
//   - the PID and the times, so a later run can tell a live job from a lost
//     one;
//   - the Progress, rewritten at most every ProgressInterval;
//   - the Outcome, once it is done.
//
// Writes are atomic (temporary file, fsync, rename), so a reader never sees a
// half-written file and a crash never leaves a corrupt one. The interface reads
// the file to drive the progress bar; on the next start it adopts whatever is
// still there, running or finished, and reports it. So "quit now, read the
// result later" is simply the same file being read a bit later.
//
// # Cancelling
//
// Stopping is deliberate and explicit, so it is a request, not a signal: the
// interface creates <id>.cancel next to the state file and the worker's
// cancellation goroutine notices it within CancelPollInterval, cancels the
// job's context and lets the engine remove its temporary file. That works the
// same on every platform and does not depend on the worker's PID still being
// the one the interface remembers.
//
// # What is *not* detached
//
// Only jobs that need no answers are. A copy, move or delete can stop and ask
// (a destination exists, the disk looks full) and those questions belong to a
// screen; those operations stay in the interface's process, and the interface
// still refuses to quit while one runs.
package jobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ThatOn3Gu7/TwinPane/internal/bookmarks"
	"github.com/ThatOn3Gu7/TwinPane/internal/compress"
	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
	"github.com/ThatOn3Gu7/TwinPane/internal/video"
)

const (
	// formatVersion is the version of the state file. A file written by a
	// newer TwinPane is read but never rewritten (see State.Readable).
	formatVersion = 1

	// DirName is the folder inside the configuration directory.
	DirName = "jobs"

	// Suffix is the state file's extension.
	Suffix = ".json"

	// CancelSuffix names the cancel request next to a state file.
	CancelSuffix = ".cancel"

	// ProgressInterval is how often the worker rewrites its state file while
	// it works. It is the resolution of the progress bar, and small enough to
	// look live without making the disk do work.
	ProgressInterval = 250 * time.Millisecond

	// CancelPollInterval is how often the worker looks for a cancel request.
	CancelPollInterval = 250 * time.Millisecond

	// StaleAfter is how long an unfinished job may go without updating its
	// state file before a later run treats it as lost (killed, power cut).
	// The worker updates every ProgressInterval, so this is generous.
	StaleAfter = 3 * time.Minute

	// MaxKeep is how many finished (adopted or unreadable) state files the
	// folder keeps, so a folder someone forgot about cannot grow forever.
	MaxKeep = 40

	// MaxFileBytes bounds the state file read from disk.
	MaxFileBytes = 64 << 10
)

// Kind is the job type.
type Kind string

const (
	// Video is a video conversion (video.Run).
	Video Kind = "video"
	// Compress creates an archive or a compressed file (compress.Create).
	Compress Kind = "compress"
)

// Kinds lists the job types this version knows, for validation and messages.
func Kinds() []Kind { return []Kind{Video, Compress} }

// Known reports whether k is a job type this version understands.
// String is the kind as it appears in messages.
func (k Kind) String() string {
	switch k {
	case Video:
		return "video conversion"
	case Compress:
		return "compression"
	}
	return string(k)
}

// Spec is everything the worker needs to do the job, plus what the interface
// needs to describe it when it is adopted on a later start.
type Spec struct {
	Kind Kind `json:"kind"`
	// Title is the task title the interface used ("Shrinking video").
	Title string `json:"title,omitempty"`
	// Sources and Dest describe the job for the task list and the history
	// record: the inputs and where the result goes.
	Sources []string `json:"sources,omitempty"`
	Dest    string   `json:"dest,omitempty"`
	// Video or Compress is the request for the kind above (exactly one).
	Video    *video.Request    `json:"video,omitempty"`
	Compress *compress.Request `json:"compress,omitempty"`
}

// Valid reports why the spec cannot be run (nil when it can).
func (s Spec) Valid() error {
	switch s.Kind {
	case Video:
		if s.Video == nil {
			return errors.New("video job without a video request")
		}
		if len(s.Video.Sources) == 0 || s.Video.Output == "" {
			return errors.New("video job without a source or an output")
		}
	case Compress:
		if s.Compress == nil {
			return errors.New("compression job without a compress request")
		}
		if len(s.Compress.Sources) == 0 || s.Compress.Output == "" {
			return errors.New("compression job without a source or an output")
		}
		if _, ok := compress.Lookup(s.Compress.Format); !ok {
			return fmt.Errorf("unknown archive format %q", s.Compress.Format)
		}
	default:
		return fmt.Errorf("unknown job kind %q", s.Kind)
	}
	return nil
}

// Outcome is the finished job, in the neutral shape both job types share and
// that survives JSON (an error is a string here; the interface turns it back
// into an error when it reports the result).
type Outcome struct {
	// Status is the history status word: success, partial, failed or canceled.
	Status   string    `json:"status"`
	Summary  string    `json:"summary,omitempty"`
	Details  []string  `json:"details,omitempty"`
	Errors   []string  `json:"errors,omitempty"`
	Excluded []string  `json:"excluded,omitempty"`
	Output   string    `json:"output,omitempty"`
	Files    int       `json:"files,omitempty"`
	Dirs     int       `json:"dirs,omitempty"`
	Links    int       `json:"links,omitempty"`
	Bytes    int64     `json:"bytes,omitempty"`
	Size     int64     `json:"size,omitempty"`
	Canceled bool      `json:"canceled,omitempty"`
	Fatal    string    `json:"fatal,omitempty"`
	Cleanup  string    `json:"cleanup,omitempty"`
	Finished time.Time `json:"finished"`
}

// Failed reports a run that did not produce its intended result.
func (o Outcome) Failed() bool { return o.Fatal != "" }

// OK reports a complete, error-free run.
func (o Outcome) OK() bool {
	return !o.Canceled && o.Fatal == "" && len(o.Errors) == 0 && len(o.Excluded) == 0
}

// Created reports whether the output file was written.
func (o Outcome) Created() bool { return !o.Canceled && o.Fatal == "" && o.Output != "" }

// State is the whole state file.
type State struct {
	Version int       `json:"version"`
	ID      string    `json:"id"`
	Spec    Spec      `json:"spec"`
	PID     int       `json:"pid,omitempty"`
	Started time.Time `json:"started"`
	Updated time.Time `json:"updated"`
	// Phase is the engine phase ("scanning", "compressing", …), kept beside
	// Progress so an unfinished job can be described at any time.
	Phase    string       `json:"phase,omitempty"`
	Progress ops.Progress `json:"progress,omitempty"`
	Done     bool         `json:"done,omitempty"`
	Outcome  *Outcome     `json:"outcome,omitempty"`
	// Lost is set by a later run that found an unfinished job which stopped
	// updating its state file: the worker died (killed, power cut). It is
	// written so the outcome is reported once and not forever.
	Lost bool `json:"lost,omitempty"`
}

// Readable reports whether this TwinPane can rewrite the file. A state written
// by a newer TwinPane is adopted read-only (it is not deleted, and its outcome
// is reported as it is).
func (s *State) Readable() bool { return s.Version <= formatVersion }

// Live reports whether the job is still running, judged from the state alone:
// it is not done and it has updated its state file recently enough.
func (s *State) Live(now time.Time, stale time.Duration) bool {
	if s == nil || s.Done || s.Lost {
		return false
	}
	if stale <= 0 {
		stale = StaleAfter
	}
	last := s.Updated
	if last.IsZero() {
		last = s.Started
	}
	return now.Sub(last) <= stale
}

// Title is the name the task list shows, falling back to the kind.
func (s *State) Title() string {
	if t := strings.TrimSpace(s.Spec.Title); t != "" {
		return t
	}
	return capitalize(s.Spec.Kind.String())
}

// ---- folders and paths -----------------------------------------------------

// DefaultDir returns the jobs folder in TwinPane's configuration directory
// (TWINPANE_CONFIG_DIR, the OS user config directory, then ~/.twinpane — the
// same policy as settings, bookmarks and history).
func DefaultDir() (string, error) {
	dir, err := bookmarks.ConfigDir(os.Getenv, os.UserConfigDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, DirName), nil
}

// NewID returns an identifier for a job started at t: sortable, and safe as a
// file name on every platform.
func NewID(t time.Time, seq int) string {
	id := "job-" + t.UTC().Format("20060102T150405.000000000")
	if seq > 0 {
		id += fmt.Sprintf("-%d", seq)
	}
	return id
}

// Path is the state file of a job in dir.
func Path(dir, id string) string { return filepath.Join(dir, id+Suffix) }

// ---- reading and writing ---------------------------------------------------

// saveMu serialises writes inside this process, so two goroutines (the worker
// writing progress and its final outcome) can never interleave a rename.
var saveMu sync.Mutex

// Save writes st atomically: a temporary file in the same directory, synced,
// then renamed over the old one. A reader therefore sees either the previous
// state or the new one, never a mixture, and a crash leaves a usable file.
func Save(path string, st *State) error {
	if st == nil {
		return errors.New("no state to save")
	}
	if st.Version == 0 {
		st.Version = formatVersion
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode job state: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create jobs folder %s: %w", dir, err)
	}
	saveMu.Lock()
	defer saveMu.Unlock()
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return fmt.Errorf("write job state: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op once the rename succeeded
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write job state: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("write job state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write job state: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("write job state: %w", err)
	}
	return nil
}

// Load reads one state file. A missing file is fs.ErrNotExist.
func Load(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxFileBytes {
		return nil, fmt.Errorf("job state %s is larger than %d bytes", path, MaxFileBytes)
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("read job state %s: %w", filepath.Base(path), err)
	}
	return &st, nil
}

// File is one state file and what it holds.
type File struct {
	Path  string
	State *State
}

// LoadDir reads every state file in dir, newest first. A missing folder is an
// empty list. Unreadable files are returned apart (they are reported once and
// then forgotten), so one damaged job never hides the others.
func LoadDir(dir string) (files []File, bad []error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, []error{fmt.Errorf("read jobs folder %s: %w", dir, err)}
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), Suffix) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		st, err := Load(path)
		if err != nil {
			bad = append(bad, err)
			continue
		}
		if st.ID == "" {
			st.ID = strings.TrimSuffix(e.Name(), Suffix)
		}
		files = append(files, File{Path: path, State: st})
	}
	sort.SliceStable(files, func(i, j int) bool {
		return files[i].State.Started.After(files[j].State.Started)
	})
	return files, bad
}

// cancelRequestPath is the cancel request that belongs to a state path. It
// fails for anything that is not a state file, so a request is never written
// next to something unrelated.
func cancelRequestPath(statePath string) (string, error) {
	dir, name := filepath.Split(statePath)
	id := strings.TrimSuffix(name, Suffix)
	if dir == "" || id == "" || id == name || strings.ContainsRune(id, filepath.Separator) {
		return "", fmt.Errorf("not a job state path: %s", statePath)
	}
	return filepath.Join(dir, id+CancelSuffix), nil
}

// Cancel asks the worker of the job at statePath to stop. The worker notices
// within CancelPollInterval; the outcome is written as usual, so the interface
// can report the cancellation exactly like a cancel it performed itself.
//
// It fails when the job is not there, so a late cancel cannot leave a request
// behind that would strike a job which has already been removed.
func Cancel(statePath string) error {
	path, err := cancelRequestPath(statePath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(statePath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("no such job: %s", statePath)
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte("cancel\n"), 0o600); err != nil {
		return fmt.Errorf("ask the job to stop: %w", err)
	}
	return nil
}

// Canceled reports whether a cancel was requested for the state path.
func Canceled(statePath string) bool {
	path, err := cancelRequestPath(statePath)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// Remove forgets a job: its state file and any cancel request. Errors are
// ignored by callers: a file that cannot be removed is pruned later.
func Remove(statePath string) {
	os.Remove(statePath)
	if path, err := cancelRequestPath(statePath); err == nil {
		os.Remove(path)
	}
}

// Prune keeps the jobs folder tidy: finished jobs beyond the keep count are
// forgotten, and so are files that cannot be read. A running job is never
// touched, and neither is a state written by a newer TwinPane.
func Prune(dir string, now time.Time) {
	files, bad := LoadDir(dir)
	_ = bad
	kept := 0
	for _, f := range files {
		st := f.State
		if !st.Done && !st.Lost {
			continue // still running (or about to report a lost run)
		}
		if !st.Readable() {
			continue // a newer TwinPane owns this one
		}
		kept++
		if kept > MaxKeep {
			Remove(f.Path)
		}
	}
}

// capitalize upper-cases the first letter (kept local: this package must not
// pull in the interface).
func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
