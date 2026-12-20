// Package ui wires two panels into the Bubble Tea application: layout, key
// dispatch, status line, footer, help overlay and (phase 2) the dialogs and
// background sessions for file operations (fileops.go, edit.go, dialog.go).
package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/ThatOn3Gu7/TwinPane/internal/activity"
	"github.com/ThatOn3Gu7/TwinPane/internal/bookmarks"
	"github.com/ThatOn3Gu7/TwinPane/internal/cloud"
	"github.com/ThatOn3Gu7/TwinPane/internal/compress"
	"github.com/ThatOn3Gu7/TwinPane/internal/editor"
	"github.com/ThatOn3Gu7/TwinPane/internal/fsys"
	"github.com/ThatOn3Gu7/TwinPane/internal/history"
	"github.com/ThatOn3Gu7/TwinPane/internal/jobs"
	"github.com/ThatOn3Gu7/TwinPane/internal/keybinding"
	"github.com/ThatOn3Gu7/TwinPane/internal/opener"
	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
	"github.com/ThatOn3Gu7/TwinPane/internal/panel"
	"github.com/ThatOn3Gu7/TwinPane/internal/pkgs"
	"github.com/ThatOn3Gu7/TwinPane/internal/proc"
	"github.com/ThatOn3Gu7/TwinPane/internal/search"
	"github.com/ThatOn3Gu7/TwinPane/internal/settings"
	"github.com/ThatOn3Gu7/TwinPane/internal/theme"
	"github.com/ThatOn3Gu7/TwinPane/internal/video"
)

const (
	minWidth  = 30
	minHeight = 7
)

// Options configures a new App.
type Options struct {
	Version string
	Lister  fsys.Lister // nil = local filesystem
	// StartDir overrides the settings' startup folders: both panels open
	// there ("" = saved folders, home by default).
	StartDir string

	// Phase 2 (all optional; nil = real system behaviour)
	Trasher   ops.Trasher // nil = ops.DefaultTrasher()
	EditorEnv *editor.Env // nil = editor.SystemEnv()
	Exec      ExecFunc    // nil = tea.Exec

	// Notice is shown in the status line at start-up (warning level).
	Notice string

	// SearchBackends lists the search backends to try in order (nil =
	// detect: fd/fdfind, find, built-in).
	SearchBackends []search.Backend

	// Phase 4
	// Mouse: mouse/touch reporting is enabled for the program (main.go
	// passes tea.WithMouseCellMotion). Bubble Tea switches it off while an
	// external editor runs and does not switch it back on, so the App
	// re-enables it when the editor returns.
	Mouse bool
	// EditorTips: before the first editor launch of a session (and again
	// after an edit that saved nothing) show the editor's save/quit keys on
	// a confirmation card that waits for Enter (see showEditTip in edit.go).
	// A double tap on a file shows that card every time, regardless.
	EditorTips bool

	// Phase 6 (all optional; nil / "" = real system behaviour)
	// LookPath finds external programs (7-Zip, termux-open, xdg-open):
	// nil = proc.LookPath.
	LookPath func(string) (string, error)
	// Getenv reads the environment for platform detection: nil = os.Getenv.
	Getenv func(string) string
	// GOOS overrides runtime.GOOS for platform detection ("" = runtime).
	GOOS string
	// Launch starts an external opener detached from the terminal and
	// reports its failure: nil = opener.Launch.
	Launch func(argv []string) error
	// BookmarksPath is the bookmarks file: "" = bookmarks.DefaultPath().
	BookmarksPath string
	// SettingsPath is the user preferences file. The command sets this to
	// settings.DefaultPath(); empty disables persistence (useful for tests).
	SettingsPath string
	// SettingsPathError reports a failure resolving the default settings path.
	SettingsPathError string
	// HistoryPath is the persistent operation history file. Empty keeps
	// history in memory only (useful for tests).
	HistoryPath string
	// HistoryPathError reports a failure resolving the default history path.
	HistoryPathError string

	// JobsDir is the folder of long jobs that run in a detached process (see
	// internal/jobs). Empty keeps those jobs in this process, where they end
	// with it (tests, embedders).
	JobsDir string
	// JobsDirError reports a failure resolving the default jobs folder.
	JobsDirError string

	// ActivityPath is the User Activity Log file. Empty disables the log
	// (tests, embedders); the command sets activity.DefaultPath().
	ActivityPath string
	// ActivityPathError reports a failure resolving the default log path.
	ActivityPathError string
	// ActivityMode overrides the "activity log" preference for this run
	// (--log-mode); empty uses the saved preference.
	ActivityMode string
	// ActivityMaxKiB and ActivityKeepDays override the log's retention for
	// this run (--log-size, --log-days); zero keeps the preference.
	ActivityMaxKiB, ActivityKeepDays int

	// KeybindingPath is the key bindings file (keybinding.json). Empty keeps
	// the built-in defaults only (tests, embedders); the command sets
	// keybinding.DefaultPath().
	KeybindingPath string
	// KeybindingPathError reports a failure resolving the default path.
	KeybindingPathError string
	// Bindings, when set, is used instead of reading the file (tests,
	// embedders).
	Bindings *keybinding.Set
}

// status levels
const (
	lvlInfo = iota
	lvlOK
	lvlWarn
	lvlErr
)

// App is the root Bubble Tea model.
type App struct {
	opts   Options
	keys   KeyMap
	theme  theme.Theme
	panels [2]*panel.Panel
	active int

	width, height int
	status        string
	statusErr     bool
	statusLevel   int
	showHelp      bool
	quitting      bool

	// phase 2 / 12: file operations and retained background task history
	dialog *dialog
	tasks  taskManager
	opSeq  int
	// compressProgress / videoProgress are the jobs whose progress window is
	// on screen (at most one). Every job, shown or not, lives in the maps
	// below until its result is dismissed, so a window can be left and
	// re-opened from the task list (jobprogress.go).
	compressProgress *compressProgressState
	videoProgress    *videoProgressState
	compressJobs     map[int]*compressProgressState
	videoJobs        map[int]*videoProgressState
	// detached maps a task id to the state file of the worker process that
	// runs it (jobworker.go). A job in this map is work whose life does not
	// depend on this process: quitting leaves it running.
	detached map[int]*detachedJob
	// jobsDir is the folder the workers write their state files to; empty
	// keeps long jobs in this process.
	jobsDir string
	// jobsLaunch starts a worker for a job; tests put their own stand-in here
	// so they never spawn a process (jobworker.go).
	jobsLaunch       func(dir string, st *jobs.State) (string, error)
	pollScheduled    bool // a job-state poll tick is pending
	detachedReleased bool // the worker jobs of this run were handed over at quit
	// quitAfterStop records "stop it and leave": every task was asked to stop
	// and the program leaves as soon as the last one has (quit.go).
	quitAfterStop bool
	comparisonSeq int
	folderSizeSeq int
	trasher       ops.Trasher
	edEnv         editor.Env
	execFn        ExecFunc

	// phase 3
	editing        bool      // the external editor owns the terminal
	quietUntil     time.Time // ignore keys until then (late terminal replies)
	now            func() time.Time
	spinning       bool                // a spinner tick is scheduled (only while a panel loads)
	pathScrolling  bool                // a path-scroll tick is scheduled (only while the path overflows)
	pathScrollText string              // the path the offset below belongs to
	pathScrollOff  int                 // first character of the visible window
	pathScrollHold int                 // frames to wait at the start of a new path
	search         *searchView         // recursive search overlay
	advancedSearch *advancedSearchView // FZF-inspired filename/content search
	advancedSeq    int
	bulk           *bulkRename     // bulk rename overlay
	comparison     *comparisonView // local directory comparison and reviewed plan
	folderSize     *folderSizeView // cancellable local folder-size analysis

	// phase 4
	showHidden   bool   // one setting for both panels (h / H / .)
	settingsPath string // persisted user preferences (empty disables persistence)
	settingsErr  error  // latest settings load/save failure

	// phase 13: the Settings screen (settings.go) and the preferences it
	// edits. Fields mirror settings.Preferences; currentPrefs() and
	// applyPreferences() map between the two.
	showSettings bool
	settingsScr  settingsScreen
	startLeft    string // startup folder, left panel ("" = home; expanded at Init)
	startRight   string
	startPane    int          // panel focused at startup: 0 left, 1 right
	defSort      fsys.SortKey // default sort; s/S keep changing the session only
	defDesc      bool
	defDirsFirst bool
	noticeCorner string        // notification corner: "br" | "bl" | "tr" | "tl"
	noticeDur    time.Duration // notification lifetime
	themeName    string        // active theme preset (theme.Preset)
	editorCmd    string        // preferred editor command line ("" = $VISUAL/$EDITOR)
	tipsPref     bool          // editor-tips preference (the flag can still disable)
	mousePref    bool          // mouse preference (flags/env can still disable)
	viewerWrap   bool          // viewer defaults for a newly opened file
	viewerNums   bool

	// Operation history: persisted in its own file (history.go).
	historyPath    string // persisted operation history (empty = memory only)
	history        *history.Store
	footerHits     []footerHit // clickable hint-bar items of the last frame
	helpScroll     int         // first line of the help screen shown
	helpScrollable bool        // the help body is taller than its viewport
	help           helpState   // help filter and layout (help.go)
	lastClick      clickState  // double-tap detection
	press          pressState  // hint-bar press awaiting its release
	drag           dragState   // scroll-indicator drag (mouse)
	seenDialog     *dialog     // dialog shown in the previous update
	dialogAt       time.Time   // when the current dialog opened
	tipsShown      map[string]bool

	// phase 5
	viewer *viewer    // built-in read-only file viewer
	props  *propsView // Properties dialog

	// locked archives: passwords typed in this session, keyed by
	// archive path. Session only — never written to disk — and forgotten as
	// soon as one is rejected.
	arcPass map[string]string

	// phase 6
	lookPath     func(string) (string, error)
	getenv       func(string) string
	goos         string
	launch       func(argv []string) error
	platCache    *platCache          // the opener platform for the hint bar
	archiveHint  *archiveHintCache   // cached ZIP/TAR browse support for the current file
	lastFormat   compress.ID         // format chosen last in the compress dialog
	formatLevels map[compress.ID]int // level index chosen per format

	// video conversion (video.go): the program to use ("" = $PATH), the last
	// mode and the last quality/size choices, then the progress window's own
	// state while a job runs.
	ffmpegPath string
	// ffmpegCap is the detection result for ffmpegPath, cached because
	// detecting runs the program once to read its version.
	ffmpegDetected *video.Capability
	ffmpegCapPath  string
	lastVideoMode  video.Mode
	videoQuality   int
	videoWidth     int

	// packages (pkgsview.go): the Packages screen, the task started by a
	// package-file install that runs without it, and the detection override
	// the tests use (nil means "ask the system").
	pkgScr       *pkgsView
	pkgRunID     int
	pkgDetect    func() pkgs.System
	bookmarks    *bookmarks.Store
	bookmarksErr error // why the bookmarks could not be loaded

	// phase 9
	sourcesSeq int // the Sources picker's latest remote listing

	// phase 11: focus mode (focus.go, focus_dest.go) — one panel at the full
	// width of the terminal. The two panels themselves keep their state.
	focus           bool
	focusPreview    bool         // show the preview/details pane when there is room
	focusPrevScroll int          // first preview row shown
	focusPrev       focusPreview // cached preview of the selected entry
	recents         []destLoc    // recent transfer destinations (this run)
	destSeq         int          // the destination picker's latest listing

	// phase 11: background task experience (live.go). live follows one task in
	// the foreground.
	live *liveTask
	// phase 12: notifications (notice.go). notice is the pop-up reporting the
	// newest result; noticeSeq identifies its countdown.
	notice        *notice
	noticeSeq     int
	noticeTicking bool

	// Key bindings: the resolved set (keybinding.json), the file it came from
	// and what happened when it was read (keybinding.go in this package).
	binds           *keybinding.Set
	keybindPath     string
	keybindErr      error
	keybindWarnings []string
	keybindCreated  bool
	keybindUpdated  bool

	// Phase 15: the User Activity Log (activity.go, activityview.go). The
	// store is nil when logging is disabled (no path, or mode "off").
	activityPath string
	actLog       *activity.Store
	actErr       error
	actMode      activity.Mode
	actMaxKiB    int
	actKeepDays  int
	actRestore   func()
	actView      *activityView
	actDialog    *dialog // dialog seen last frame (activity log diffing)
	actScreen    string  // screen seen last frame
	actExited    bool

	// The trash: the store deletions move into (nil when the session has no
	// usable trash — see trasher above), the screen that shows it, and the
	// retention the sweep uses (29 days by default).
	trashStore     *ops.TrashStore
	trashScr       *trashView
	trashKeepDays  int
	trashItems     int       // cached count, for the screen header and Settings row
	trashBytes     int64     // cached size, same
	trashLastSweep time.Time // when the trash was last swept (session sweeps)
	trashSweeping  bool      // a sweep is running (never start a second one)
	trashBusy      bool      // a restore/delete/empty is running in the background
	trashBusyLabel string    // what it is doing, for the row and the screen header
}

// New creates the application model.
func New(opts Options) *App {
	a := &App{opts: opts, keys: DefaultKeys(), theme: theme.Default(), tasks: newTaskManager()}
	a.trasher = opts.Trasher
	if a.trasher == nil {
		a.trasher = ops.DefaultTrasher()
	}
	// The UI needs the store itself to list, restore and purge; a custom
	// Trasher (tests, embedders) that is not a store simply has no screen.
	a.trashStore, _ = a.trasher.(*ops.TrashStore)
	a.trashKeepDays = ops.TrashKeepDaysDef
	a.refreshTrashStats()
	a.edEnv = editor.SystemEnv()
	if opts.EditorEnv != nil {
		a.edEnv = *opts.EditorEnv
	}
	a.execFn = opts.Exec
	if a.execFn == nil {
		a.execFn = tea.Exec
	}
	a.now = time.Now
	a.tipsShown = map[string]bool{}
	a.lookPath = opts.LookPath
	if a.lookPath == nil {
		a.lookPath = proc.LookPath
	}
	a.getenv = opts.Getenv
	if a.getenv == nil {
		a.getenv = os.Getenv
	}
	a.goos = opts.GOOS
	if a.goos == "" {
		a.goos = runtime.GOOS
	}
	a.launch = opts.Launch
	if a.launch == nil {
		a.launch = func(argv []string) error { return opener.Launch(argv, opener.LaunchWait) }
	}
	a.formatLevels = map[compress.ID]int{}
	// Detached long jobs: their state files live beside the history, so the
	// next start can report how they ended even if this one is gone.
	a.jobsDir = opts.JobsDir
	// Long jobs start in a worker process of their own (jobworker.go).
	a.jobsLaunch = jobs.Launch
	// Defaults matching historic behaviour; the settings file overrides them.
	a.focusPreview = true
	a.tipsPref = true
	a.mousePref = true
	a.viewerWrap, a.viewerNums = true, true
	a.noticeCorner, a.noticeDur = "br", noticeLife
	a.themeName = "default"
	a.defSort, a.defDesc, a.defDirsFirst = fsys.SortName, false, true
	a.settingsPath = opts.SettingsPath
	prefs := settings.Default()
	if opts.SettingsPathError != "" {
		a.settingsErr = fmt.Errorf("%s", opts.SettingsPathError)
	} else if a.settingsPath != "" {
		loaded, err := settings.Load(a.settingsPath)
		a.settingsErr = err
		if err == nil {
			prefs = loaded
			a.applyPreferences(prefs)
		}
	}
	if opts.StartDir != "" {
		// Explicit start directory (tests and embedders): both panels use it.
		a.startLeft, a.startRight = opts.StartDir, opts.StartDir
	}
	if a.startPane == 1 {
		a.active = 1
	}
	// Operation history: one dedicated file in the config directory, holding
	// as many runs as the settings' retention limit says. Without a path the
	// records still exist for this run, but are forgotten on exit.
	histOpts := history.Options{MaxSessions: prefs.HistorySessions, Version: opts.Version}
	var historyErr error
	a.historyPath = opts.HistoryPath
	if opts.HistoryPathError != "" {
		historyErr = fmt.Errorf("%s", opts.HistoryPathError)
	} else if a.historyPath != "" {
		a.history, historyErr = history.Open(a.historyPath, histOpts)
	}
	if a.history == nil {
		a.history, _ = history.Memory(histOpts)
	}
	// The activity log shares the history's run ID, so the two records can be
	// read together. It is opened before the first panel load, so the startup
	// itself is in the log.
	a.initActivityLog(opts.ActivityPath, opts.ActivityPathError, opts.ActivityMode)
	a.loadBindings()
	a.panels[0] = panel.New(0, a.localLister(opts.Lister))
	a.panels[1] = panel.New(1, a.localLister(opts.Lister))
	// Install the effective preferences before Init starts either panel's
	// first load. Each SetX updates the option without reloading an
	// uninitialized panel.
	a.panels[0].SetShowHidden(a.showHidden)
	a.panels[1].SetShowHidden(a.showHidden)
	a.panels[0].SetSort(a.defSort, a.defDesc)
	a.panels[1].SetSort(a.defSort, a.defDesc)
	a.panels[0].SetDirsFirst(a.defDirsFirst)
	a.panels[1].SetDirsFirst(a.defDirsFirst)
	var notices []string
	if opts.Notice != "" {
		notices = append(notices, opts.Notice)
	}
	if a.settingsErr != nil {
		notices = append(notices, "settings: "+a.settingsErr.Error())
	}
	if historyErr != nil {
		notices = append(notices, "history: "+historyErr.Error())
	}
	notices = append(notices, a.keybindNotices()...)
	if opts.JobsDirError != "" {
		notices = append(notices, "jobs: "+opts.JobsDirError+" — long jobs will stop when TwinPane exits")
	}
	if note := a.takeTrashRecreated(); note != "" {
		notices = append(notices, note)
	}
	if len(notices) > 0 {
		// One place only: the pop-up carries the whole explanation of what did
		// not load (one item per line) and the activity log keeps the line, so
		// the status row is left to the panels instead of repeating it.
		a.logStatus(strings.Join(notices, " · "), lvlWarn)
		a.notify(noticeWarn, "Startup", notices[0], notices[1:]...)
	}
	if a.settingsErr != nil {
		a.logRecovery("recovery.settings", "settings: "+a.settingsErr.Error())
	}
	if historyErr != nil {
		a.logRecovery("recovery.history", "history: "+historyErr.Error())
	}
	if a.keybindErr != nil {
		a.logRecovery("recovery.keybindings", "key bindings: "+a.keybindErr.Error())
	}
	return a
}

// Init loads both panels in their configured startup folders (settings:
// startup left/right, both overridden by Options.StartDir; empty = home) and
// adopts the long jobs of earlier sessions that ran in a worker process.
func (a *App) Init() tea.Cmd {
	return tea.Batch(
		tea.SetWindowTitle("TwinPane"),
		a.panels[0].Load(expandHomeDir(a.startLeft), "", panel.LoadForce),
		a.panels[1].Load(expandHomeDir(a.startRight), "", panel.LoadForce),
		// Removing expired items needs no daemon: it happens when TwinPane
		// starts, and every few hours while it stays open.
		a.trashSweepCmd(),
		// Jobs that kept running (or finished) while TwinPane was closed are
		// reported now, on a usable screen (jobworker.go).
		a.adoptJobs(),
	)
}

// applyPreferences installs loaded (or reset) preference values on the App.
// Panel-affecting values are pushed to the panels by the caller through
// syncPanelsWithPreferences; startup folders and the starting pane take
// effect on the next start.
func (a *App) applyPreferences(p settings.Preferences) {
	p = p.Normalized()
	a.showHidden = p.ShowHidden
	a.startLeft, a.startRight = p.Startup.Left, p.Startup.Right
	a.startPane = 0
	if p.Startup.Pane == "right" {
		a.startPane = 1
	}
	key, _ := fsys.ParseSortKey(p.Sort.Key)
	a.defSort, a.defDesc, a.defDirsFirst = key, p.Sort.Desc, p.Sort.DirsFirst
	a.focusPreview = p.FocusPreview
	a.noticeCorner, a.noticeDur = p.Notice.Corner, p.Duration()
	a.trashKeepDays = p.Trash.KeepDays()
	a.themeName = p.Theme
	if th, ok := theme.Preset(a.themeName); ok {
		a.theme = th
	} else {
		a.themeName, a.theme = "default", theme.Default()
	}
	a.editorCmd = p.Editor.Command
	a.tipsPref, a.mousePref = p.Editor.Tips, p.Mouse
	a.viewerWrap, a.viewerNums = p.Viewer.Wrap, p.Viewer.Numbers
	a.lastFormat = compress.ID(p.Compress.Format)
	a.ffmpegPath = p.Video.Tool
	a.lastVideoMode = video.Mode(p.Video.Mode)
	if a.lastVideoMode != video.Repackage {
		a.lastVideoMode = video.Shrink
	}
	a.videoQuality = video.QualityIndex(p.Video.Quality)
	a.videoWidth = video.ChoiceIndex(p.Video.Width)
	for id, lv := range p.Compress.Levels {
		a.formatLevels[compress.ID(id)] = lv
	}
	// A reset brings the history retention back to its default too.
	if a.history != nil {
		_ = a.history.SetLimit(p.HistorySessions)
	}
	a.actMode = activity.ParseMode(p.Activity.Mode)
	a.actMaxKiB, a.actKeepDays = p.Activity.MaxKiB, p.Activity.KeepDays
	if a.actLog != nil {
		a.actLog.SetMode(a.actMode)
	}
}

// syncPanelsWithPreferences applies the panel-affecting preferences to both
// panels. Reloading only happens for panels that have a path (before Init
// the options are simply set).
func (a *App) syncPanelsWithPreferences() tea.Cmd {
	return tea.Batch(
		a.panels[0].SetShowHidden(a.showHidden), a.panels[1].SetShowHidden(a.showHidden),
		a.panels[0].SetSort(a.defSort, a.defDesc), a.panels[1].SetSort(a.defSort, a.defDesc),
		a.panels[0].SetDirsFirst(a.defDirsFirst), a.panels[1].SetDirsFirst(a.defDirsFirst),
	)
}

// currentPrefs snapshots the preference fields as they are now, for saving.
// Session-only state (a sort cycled with s/S, live panel folders) does not
// belong here: only values the settings screen edits are included.
func (a *App) currentPrefs() settings.Preferences {
	pane := "left"
	if a.startPane == 1 {
		pane = "right"
	}
	levels := make(map[string]int, len(a.formatLevels))
	for id, lv := range a.formatLevels {
		if id != "" {
			levels[string(id)] = lv
		}
	}
	return settings.Preferences{
		ShowHidden:   a.showHidden,
		Startup:      settings.StartupPrefs{Left: a.startLeft, Right: a.startRight, Pane: pane},
		Sort:         settings.SortPrefs{Key: a.defSort.String(), Desc: a.defDesc, DirsFirst: a.defDirsFirst},
		FocusPreview: a.focusPreview,
		Notice:       settings.NoticePrefs{Corner: a.noticeCorner, Duration: int(a.noticeDur / time.Second)},
		Theme:        a.themeName,
		Editor:       settings.EditorPrefs{Command: a.editorCmd, Tips: a.tipsPref},
		Mouse:        a.mousePref,
		Viewer:       settings.ViewerPrefs{Wrap: a.viewerWrap, Numbers: a.viewerNums},
		Compress:     settings.CompressPrefs{Format: string(a.lastFormat), Levels: levels},
		Video: settings.VideoPrefs{
			Tool:    a.ffmpegPath,
			Mode:    string(a.lastVideoMode),
			Quality: a.videoQuality,
			Width:   a.videoWidth,
		},
		// Retention belongs to the history store; the settings file records it.
		HistorySessions: a.historyRetention(),
		// The activity log's retention and mode live here: they are what the
		// Settings screen edits (the store is re-created on the next start).
		Activity: settings.ActivityPrefs{Mode: a.actMode.String(), MaxKiB: a.actMaxKiB, KeepDays: a.actKeepDays},
		Trash:    settings.TrashPrefs{Days: a.trashKeepDays},
	}
}

// savePrefs writes the current preferences. feedback reports the outcome on
// the status line (settings screen changes); silent mode is for frequent
// updates that have their own message (h, the compress dialog).
func (a *App) savePrefs(feedback bool) {
	if a.settingsPath == "" {
		if feedback {
			a.setStatusRow("settings are not persisted in this session", lvlInfo)
		}
		return
	}
	if err := settings.Save(a.settingsPath, a.currentPrefs()); err != nil {
		a.settingsErr = err
		if feedback {
			a.setStatusRow("settings not saved: "+errText(err), lvlWarn)
		}
		return
	}
	a.settingsErr = nil
	if feedback {
		a.setStatusRow("settings saved", lvlInfo)
	}
}

// Accessors (used by tests and future components).
func (a *App) Active() int               { return a.active }
func (a *App) Panel(i int) *panel.Panel  { return a.panels[i] }
func (a *App) ActivePanel() *panel.Panel { return a.panels[a.active] }
func (a *App) Status() (string, bool)    { return a.status, a.statusErr }
func (a *App) HelpVisible() bool         { return a.showHelp }
func (a *App) ShowHidden() bool          { return a.showHidden }
func (a *App) History() *history.Store   { return a.history }

// setStatusRow writes a message into the status row and nowhere else. It is for
// what belongs next to the panels and is not an outcome: progress ("Checking
// copy paths…"), prompts ("press y to confirm"), mode and state notes ("sort by
// name", "hidden: shown"), navigation ("back to /home/me"), counts and filter
// labels. Everything that reports *what happened* goes through noteStatus
// instead, so the two surfaces cannot be confused: the row is a place you look
// at while working, the pop-up is a place a result is delivered.
//
// The row is one line, so a message too wide for it is moved into a pop-up by
// noteLongStatus rather than being cut silently.
func (a *App) setStatusRow(msg string, lvl int) {
	a.status, a.statusErr, a.statusLevel = msg, lvl == lvlErr, lvl
	// Warnings and errors end up here, which makes this the one place that
	// needs to know about them (see activity.go).
	a.logStatus(msg, lvl)
	a.noteLongStatus(msg, lvl)
}

// noteLongStatus moves a status message that the status row cannot show in
// full into a notification. The row is one line and cuts what does not fit, and
// the tail is often the part that matters ("… put the cursor on an item", "… or
// M → Focus mode shows one panel at full width", the line of keybinding.json
// that has to be fixed). Cutting is silent, so the whole text goes to the pop-up
// instead, where it wraps, is replaced by the next message like any result, and
// grows to the whole thing when tapped.
func (a *App) noteLongStatus(msg string, lvl int) {
	if msg == "" || a.width <= 0 || a.quitting {
		return // no width yet: the first resize draws the row and the message
	}
	// The row spends one cell on its leading space and two on the level's icon.
	if ansi.StringWidth(msg)+3 <= a.width {
		return
	}
	// notify() keeps a pop-up that already shows this very text (a repeated
	// message only restarts its countdown), and the row is cleared either way:
	// leaving the sentence there next to the box is the duplicate this whole
	// path exists to prevent.
	a.notify(resultKind(lvl), "", msg)
	a.hideStatus()
}

// hideStatus takes the message out of the status row because the notification
// now carries it: the same sentence in both places reads as two messages. It is
// only cleared when the pop-up can actually be drawn, so on a terminal too small
// for one the row keeps the text, which is then the only place it appears. A
// dialog holds the row for the same reason: the pop-up waits behind it.
func (a *App) hideStatus() {
	if _, _, _, _, ok := a.noticeRect(); ok {
		a.status, a.statusErr = "", false
	}
}

// noteResult is a result that used to be written into the status row: it is
// logged as the row would have logged it, shown in the notification, and taken
// out of the row, so the outcome is reported once and where it can be read in
// full. When no pop-up can be drawn at all — a dialog owns the screen, or the
// terminal is at its smallest — the row keeps the message instead, because a
// result that is reported nowhere is worse than one reported plainly.
func (a *App) noteResult(lvl int, log, head, msg string, body ...string) {
	a.logStatus(log, lvl)
	a.notify(resultKind(lvl), head, msg, body...)
	a.hideStatus()
	if _, _, _, _, ok := a.noticeRect(); !ok {
		a.setStatusOnly(msg, lvl)
	}
}

// noteStatus reports a message that is a result — something happened, whether
// the user asked for it or not: an operation finished or failed, a folder could
// not be listed, a file is not what the action needs, a setting took effect.
// It is logged under the line the row would have held, shown in the pop-up and
// taken out of the row, so one outcome is one message. Repeated and back-to-back
// results replace each other in the same box instead of slipping into the row
// underneath it.
func (a *App) noteStatus(lvl int, msg string, body ...string) {
	a.noteResult(lvl, msg, "", msg, body...)
}

// setStatusOnly puts a message in the status row without logging it or raising
// a notification: it is the fallback for a result that has no pop-up to live in.
func (a *App) setStatusOnly(msg string, lvl int) {
	a.status, a.statusErr, a.statusLevel = msg, lvl == lvlErr, lvl
}

// Busy reports whether any background file operation is still active.
func (a *App) Busy() bool { return a.busy() }

// DialogOpen reports whether a modal dialog is shown (used by tests).
func (a *App) DialogOpen() bool { return a.dialog != nil }

// Update handles messages.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m, cmd := a.update(msg)
	if _, isKey := msg.(tea.KeyMsg); isKey {
		// Expired items are removed without a daemon: at start-up, and here
		// when a session has been open long enough. A key press is the one
		// moment something is known to be happening.
		if sweep := a.trashMaybeSweep(); sweep != nil {
			cmd = tea.Batch(cmd, sweep)
		}
	}
	if !a.quitting {
		a.showNextTaskPrompt()
	}
	if a.dialog != a.seenDialog {
		// a dialog opened (or was replaced): mouse clicks on it are ignored
		// for a moment so a double tap cannot press one of its buttons
		a.seenDialog = a.dialog
		a.dialogAt = a.now()
		a.press = pressState{}
	}
	a.syncSelections()
	a.syncBadges()
	a.syncMode()
	a.logUIChanges()
	// An open quit question is re-answered against the tasks that are left: a
	// task that finished meanwhile disappears from it, and an option that
	// became impossible is no longer offered.
	a.refreshQuitDialog()
	if a.quitAfterStop && !a.busy() {
		// "Stop it and leave": every task has stopped, so the exit the user
		// asked for can finally happen.
		a.quitAfterStop = false
		a.quitting = true
		cmd = tea.Batch(cmd, tea.Quit)
	}
	if a.quitting && !a.detachedReleased {
		// Quitting does not stop a worker process: the jobs it runs outlive
		// this interface and the next start reports how they ended.
		a.detachedReleased = true
		a.releaseDetachedJobs()
	}
	if a.quitting && !a.actExited {
		a.actExited = true
		a.closeActivityLog()
	}
	cmd = a.pollJobs(cmd)
	return m, a.syncNotice(a.syncSpinner(a.syncPathScroll(cmd)))
}

// spinInterval is the frame time of the loading spinner.
const spinInterval = 100 * time.Millisecond

// spinTickMsg advances the loading spinners.
type spinTickMsg struct{}

// syncSpinner schedules the next spinner frame while a panel is loading
// (a remote listing can take seconds). One tick is pending at a time, and
// none once nothing loads, so an idle TwinPane does no work.
func (a *App) syncSpinner(cmd tea.Cmd) tea.Cmd {
	if a.spinning || !(a.panels[0].Loading() || a.panels[1].Loading()) {
		return cmd
	}
	a.spinning = true
	return tea.Batch(cmd, tea.Tick(spinInterval, func(time.Time) tea.Msg { return spinTickMsg{} }))
}

// pathScrollInterval is the frame time of the status row's path marquee.
const pathScrollInterval = 150 * time.Millisecond

// pathScrollGap is the blank kept between the end of a scrolled path and its
// start when it wraps around, so the two never touch.
const pathScrollGap = 8

// pathScrollHold is how many frames a new path rests at its beginning before
// it starts walking: a full second at the default frame time, which is enough
// to read the first part of the path (usually the part that says where you are).
const pathScrollHold = 7

// pathScrollMsg advances the status row's path marquee.
type pathScrollMsg struct{}

// syncPathScroll schedules the next marquee frame while the status row is
// showing a path that does not fit. One tick is pending at a time, and none
// once the row has something else to say or the path fits again, so an idle
// TwinPane — or one with a short path — does no work for this.
func (a *App) syncPathScroll(cmd tea.Cmd) tea.Cmd {
	if a.overlayOwnsScreen() {
		// The row is behind a window that has the user's attention; walking
		// it underneath would repaint the screen for nothing.
		a.pathScrolling, a.pathScrollText, a.pathScrollOff = false, "", 0
		return cmd
	}
	text, ok := a.pathRowText()
	if !ok || ansi.StringWidth(" "+text) <= a.width {
		a.pathScrolling, a.pathScrollText, a.pathScrollOff = false, "", 0
		return cmd
	}
	if a.pathScrollText != text {
		// A new path (or a resize) starts the marquee from its beginning.
		a.pathScrollText, a.pathScrollOff, a.pathScrollHold = text, 0, pathScrollHold
	}
	if a.pathScrolling {
		return cmd
	}
	a.pathScrolling = true
	return tea.Batch(cmd, tea.Tick(pathScrollInterval, func(time.Time) tea.Msg { return pathScrollMsg{} }))
}

// overlayOwnsScreen reports whether something is floating over the panels and
// keeping the keyboard: the help screen, the Settings window, the live progress
// window or a dialog. The status row is still drawn, but nobody is reading it.
func (a *App) overlayOwnsScreen() bool {
	return a.showHelp || a.showSettings || a.live != nil || a.dialog != nil
}

// pathRowText is the path the status row falls back to when nothing else is
// reporting there, and whether this frame's row is that path. The conditions
// mirror statusView: a message, a running task, the viewer's position and the
// properties card all outrank the path.
func (a *App) pathRowText() (string, bool) {
	text := a.status
	if n := a.notice; n != nil && text != "" && text == n.msg {
		if _, _, _, _, ok := a.noticeRect(); ok {
			text = ""
		}
	}
	if text != "" || a.taskCountText() != "" {
		return "", false
	}
	if a.viewer != nil && a.viewerPosition() != "" {
		return "", false
	}
	if a.props != nil && a.props.info != nil {
		return "", false
	}
	if e, ok := a.ActivePanel().Current(); ok && !e.IsParent {
		return fsys.SanitizeName(e.Path), true
	}
	return fsys.SanitizeName(a.ActivePanel().Path()), true
}

// syncSelections mirrors the selection while both panels show the same
// directory: they then share one selection set (the union of both when they
// meet), so selecting in one panel shows in the other at once. A panel that
// changes directory gets a fresh selection of its own (panel.Apply).
func (a *App) syncSelections() {
	l, r := a.panels[0], a.panels[1]
	same := l.Path() != "" && l.Path() == r.Path() && l.Err() == nil && r.Err() == nil
	switch {
	case same && !panel.SharesSelection(l, r):
		panel.ShareSelection(l, r)
	case !same && panel.SharesSelection(l, r):
		r.Unshare()
	}
}

func (a *App) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		a.layout()
		return a, nil

	case pathScrollMsg:
		a.pathScrolling = false
		switch {
		case a.pathScrollHold > 0:
			a.pathScrollHold--
		case a.pathScrollText != "":
			// The window walks one column per frame and wraps after the
			// path and the blank that separates it from its own start.
			loop := len([]rune(a.pathScrollText)) + pathScrollGap
			a.pathScrollOff = (a.pathScrollOff + 1) % loop
		}
		return a, nil // Update schedules the next frame if it is still needed

	case spinTickMsg:
		a.spinning = false
		for _, p := range a.panels {
			p.SpinnerTick()
		}
		return a, nil // Update schedules the next frame if still loading

	case noticeTickMsg:
		a.noticeAdvance(msg)
		return a, nil

	case compressPulseMsg:
		// The pulse animates the window; it stops when the job finished or
		// its window was left (re-opening it starts a new pulse).
		if cp, ok := a.compressJobs[msg.id]; ok && !cp.finished && a.compressProgress == cp {
			cp.frame++
			a.updateCompressionDialog()
			return a, a.compressPulse(msg.id)
		}
		return a, nil

	case videoPulseMsg:
		if vp, ok := a.videoJobs[msg.id]; ok && !vp.finished && a.videoProgress == vp {
			vp.frame++
			a.updateVideoDialog()
			return a, a.videoPulse(msg.id)
		}
		return a, nil

	case openDoneMsg:
		a.openDone(msg)
		return a, nil
	case runDoneMsg:
		return a, a.runDone(msg)
	case editorDoneMsg:
		return a, a.editorDone(msg)

	case tea.MouseMsg:
		return a, a.handleMouse(msg)

	case searchMsg:
		return a, a.searchUpdate(msg)

	case advancedSearchMsg:
		return a, a.advancedSearchUpdate(msg)

	case compareDoneMsg:
		a.comparisonDone(msg)
		return a, nil

	case folderSizeEventMsg:
		return a, a.folderSizeEvent(msg)

	case bulkDoneMsg:
		return a, a.bulkDone(msg)

	case pkgsLoadedMsg:
		if a.pkgScr != nil {
			a.pkgScr.applyLoaded(msg)
		}
		return a, nil

	case trashSweptMsg:
		return a, a.trashSwept(msg)

	case trashRestoredMsg:
		return a, a.trashRestored(msg)

	case trashRemovedMsg:
		return a, a.trashRemoved(msg)

	case trashEmptiedMsg:
		return a, a.trashEmptied(msg)

	case panel.LoadedMsg:
		if msg.PanelID < 0 || msg.PanelID > 1 {
			return a, nil
		}
		if msg.Err == nil && a.trashHiddenPath(msg.Listing.Path) {
			// TwinPane's own folder (the trash, or the data folder around
			// it): the panels stay out of it, whatever path led here —
			// a startup folder, Go to, a bookmark, a pasted path.
			return a, a.leaveHidden(msg.PanelID, msg.Listing.Path)
		}
		p := a.panels[msg.PanelID]
		wasArc, wasRem := p.Archive(), p.Source()
		wasPath := p.Path()
		if err := p.Apply(msg); err != nil {
			switch {
			case cloud.KindOf(err) == cloud.KindCanceled:
				a.noteStatus(lvlWarn, "listing cancelled — the panel stays where it was")
			case msg.Rem != nil:
				a.noteStatus(lvlErr, msg.Rem.Remote.Name+": "+err.Error())
			default:
				a.noteStatus(lvlErr, err.Error())
			}
		} else if p.Archive() != nil && wasArc == nil {
			a.archiveOpened(p)
		} else if src := p.Source(); src != nil && (wasRem == nil || wasRem.Remote != src.Remote) {
			a.remoteOpened(p)
		}
		a.logNavigation(msg.PanelID, wasPath, p.Path())
		return a, nil

	case jobPollMsg:
		// A tick asking for the state files of the jobs that run in a worker
		// process (jobworker.go).
		return a, a.handleJobPoll()

	case remotesMsg:
		a.remotesLoaded(msg)
		return a, nil

	case viewLoadedMsg:
		return a, a.viewerLoaded(msg)
	case viewSyntaxMsg:
		a.viewerSyntaxLoaded(msg)
		return a, nil

	case tea.KeyMsg:
		if a.keyBlocked() {
			return a, nil
		}
		a.lastClick = clickState{} // a key between two taps is no double tap
		// A text field in a dialog receives the raw message, including
		// multi-rune input and bracketed paste. So does a pick list with a
		// filter field (the format chooser).
		if a.dialog != nil && (a.dialog.input != nil || a.dialog.filter != nil) {
			return a, a.dialogKey(msg)
		}
		if a.dialog == nil && a.tasks.showing {
			return a, a.taskViewKey(msg)
		}
		if a.dialog == nil && a.trashScr != nil {
			return a, a.trashKey(msg)
		}
		if a.dialog == nil && a.pkgScr != nil {
			return a, a.pkgKey(msg)
		}
		// A notification is dismissed with Esc where Esc means nothing else.
		// Everywhere else Esc keeps its own meaning (closing the task list, a
		// dialog, leaving the live progress window), so no shortcut is taken away.
		if a.notice != nil && a.is("browse.cancel", msg) && a.noticeEscDismisses() {
			a.dismissNotice()
			return a, nil
		}
		if a.dialog == nil && a.actView != nil {
			return a, a.activityKey(msg)
		}
		if a.dialog == nil && a.live != nil && !a.showHelp {
			return a, a.liveKey(msg)
		}
		if a.dialog == nil && a.folderSize != nil && !a.showHelp {
			return a, a.folderSizeKey(msg)
		}
		if a.dialog == nil && a.comparison != nil && !a.showHelp {
			return a, a.comparisonKey(msg)
		}
		if a.dialog == nil && a.is("browse.interrupt", msg) {
			// ^C is a deliberate interrupt, so it still stops the latest task;
			// Esc (browse.cancel) never does (see handleKey's Cancel arm).
			if s := a.tasks.latestActive(); s != nil {
				a.cancelTask(s.id)
				return a, nil
			}
		}
		// So does the help screen's filter field while it has the focus.
		if a.showHelp && a.help.typing && a.dialog == nil && msg.String() != "ctrl+c" {
			return a, a.helpKey(msg)
		}
		// Overlays with their own key handling (search results, bulk
		// rename) get the raw message too; they handle bursts themselves.
		// Phase 5 overlays: the Properties dialog and the viewer.
		if a.dialog == nil && a.props != nil && !a.showHelp {
			return a, a.propsKey(msg)
		}
		if a.dialog == nil && a.viewer != nil && !a.showHelp {
			return a, a.viewerKey(msg)
		}
		if a.dialog == nil && a.advancedSearch != nil && !a.showHelp {
			return a, a.advancedSearchKey(msg)
		}
		if a.dialog == nil && a.search != nil {
			return a, a.searchKey(msg)
		}
		if a.dialog == nil && a.bulk != nil {
			return a, a.bulkKey(msg)
		}
		// Several runes in one KeyMsg come from key auto-repeat ("jjj"),
		// very fast typing, typeahead buffered while TwinPane was busy, or
		// terminal replies that arrived late (e.g. after the editor exited).
		// Only the first rune is treated as a command; the rest are applied
		// only while they are movement/selection keys, and the burst stops at
		// the first other rune. So "e:wq" typed ahead opens the editor but
		// never quits, and "dy" cannot answer the dialog that "d" opened.
		// Alt-prefixed bursts are unparsed escape sequences and pastes have
		// no target outside text fields: both are dropped.
		if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 {
			if msg.Paste || msg.Alt {
				return a, nil
			}
			var cmds []tea.Cmd
			before := a.uiState()
			for i, r := range msg.Runes {
				// Movement keys may continue the burst only while nothing
				// else changed: no dialog opened or closed, no overlay,
				// operation, help screen or editor started, not quitting.
				if i > 0 && (!a.burstSafe(r) || a.uiState() != before) {
					break
				}
				_, cmd := a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
				cmds = append(cmds, cmd)
			}
			return a, tea.Batch(cmds...) // per-panel load sequencing drops stale results
		}
		return a.handleKey(msg)
	}
	if cmd, ok := a.handleOpMsg(msg); ok {
		return a, cmd
	}
	return a, nil
}

// uiState captures what decides how the next key is interpreted (see the
// burst handling in Update).
type uiState struct {
	dialog                                  *dialog
	activity                                bool
	settings                                bool
	search                                  *searchView
	advancedSearch                          *advancedSearchView
	bulk                                    *bulkRename
	tasks                                   bool
	busy, quitting, editing, help, inputBox bool
	viewer                                  *viewer
	props                                   *propsView
	comparison                              *comparisonView
	folderSize                              *folderSizeView
	trash                                   bool
	pkgs                                    bool
}

func (a *App) uiState() uiState {
	return uiState{
		dialog: a.dialog, search: a.search, advancedSearch: a.advancedSearch, bulk: a.bulk, tasks: a.tasks.showing,
		settings: a.showSettings,
		busy:     a.busy(), quitting: a.quitting, editing: a.editing, help: a.showHelp,
		inputBox: a.dialog != nil && (a.dialog.input != nil || a.dialog.filter != nil), viewer: a.viewer, props: a.props,
		comparison: a.comparison, folderSize: a.folderSize, activity: a.actView != nil,
		trash: a.trashScr != nil, pkgs: a.pkgScr != nil,
	}
}

func (a *App) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := a.keys
	if a.dialog != nil {
		return a, a.dialogKey(msg)
	}
	if a.tasks.showing {
		return a, a.taskViewKey(msg)
	}
	if a.trashScr != nil {
		return a, a.trashKey(msg)
	}
	if a.pkgScr != nil {
		return a, a.pkgKey(msg)
	}
	if a.is("browse.interrupt", msg) {
		// ^C is the one key that interrupts work from the panels; with nothing
		// running it quits. Esc deliberately does neither (see below).
		if s := a.tasks.latestActive(); s != nil {
			a.cancelTask(s.id)
			return a, nil
		}
		a.quitting = true
		return a, tea.Quit
	}
	if a.actView != nil {
		return a, a.activityKey(msg) // activityview.go
	}
	if a.showHelp {
		return a, a.helpKey(msg) // help.go
	}
	if a.showSettings {
		return a, a.settingsKey(msg) // settings.go
	}
	if a.quitting {
		return a, nil
	}
	if msg.Type == keyFocusMode || a.is("browse.focus", msg) {
		// The focus-mode toggle. Ctrl+O is a plain Ctrl-only key event, so
		// it works in terminals and on-screen keyboards (Termux, Gboard)
		// that cannot report modified keys without an enhanced protocol.
		// Every overlay (dialog, tasks, help, viewer, search, properties,
		// bulk rename, folder sizes, comparison) returned above, so the
		// toggle can never fire from inside one.
		return a, a.toggleFocus()
	}

	a.setStatusRow("", lvlInfo)
	a.logKeyAction(msg)
	p := a.panels[a.active]
	if p.InRemote() {
		if what := a.remoteUnsupported(msg); what != "" {
			a.refuseOnRemote(what)
			return a, nil
		}
	}
	switch {
	case k.Trash.Matches(msg):
		return a, a.openTrash()
	case k.Tasks.Matches(msg):
		a.openTasks()
	case k.Activity.Matches(msg):
		return a, a.openActivityView()
	case k.Quit.Matches(msg):
		// Nothing runs: leave at once. Something runs: ask what to do with it
		// (quit.go) — a task is never closed over without a word.
		return a, a.requestQuit()
	case k.Help.Matches(msg):
		a.openHelp()
	case k.Settings.Matches(msg):
		return a, a.openSettings()
	case k.Switch.Matches(msg):
		a.active = 1 - a.active
	case k.Up.Matches(msg):
		p.Up()
	case k.Down.Matches(msg):
		p.Down()
	case k.PageUp.Matches(msg):
		p.PageUp()
	case k.PageDown.Matches(msg):
		p.PageDown()
	case k.Top.Matches(msg):
		p.Top()
	case k.Bottom.Matches(msg):
		p.Bottom()
	case k.Open.Matches(msg):
		if cmd := p.Open(); cmd != nil {
			return a, cmd
		}
		if e, ok := p.Current(); ok && !e.IsDir {
			return a, a.openFile(p, e, false)
		}
	case k.Parent.Matches(msg):
		return a, p.Parent()
	case k.Back.Matches(msg):
		return a, a.navMove(p, true)
	case k.Forward.Matches(msg):
		return a, a.navMove(p, false)
	case k.Home.Matches(msg):
		if p.InRemote() {
			return a, p.GoLocal(fsys.HomeDir(), "")
		}
		return a, p.ChangeDir(fsys.HomeDir())
	case k.SyncOther.Matches(msg):
		other := a.panels[1-a.active]
		focus := ""
		if e, ok := p.Current(); ok && !e.IsParent {
			focus = e.Name
		}
		switch {
		case p.InRemote():
			// the other panel shows the same remote folder
			return a, other.OpenRemoteAt(p.Source(), p.Location(), focus)
		case other.InRemote() && !p.InArchive():
			return a, other.GoLocal(p.Path(), focus)
		}
		if p.InArchive() {
			// the other panel shows the folder containing the archive
			if other.InRemote() {
				return a, other.GoLocal(p.RealDir(), filepath.Base(p.Archive().Path))
			}
			return a, other.Load(p.RealDir(), filepath.Base(p.Archive().Path), panel.LoadNavigate)
		}
		return a, other.Load(p.Path(), focus, panel.LoadNavigate)
	case k.Compare.Matches(msg):
		return a, a.beginDirectoryCompare()
	case k.FolderSize.Matches(msg):
		return a, a.beginFolderSize()
	case k.Select.Matches(msg):
		p.ToggleSelect()
	case k.SelectAll.Matches(msg):
		p.SelectAll()
	case k.Unselect.Matches(msg):
		p.ClearSelection()
	case k.Hidden.Matches(msg):
		return a, a.toggleHidden()
	case k.Sort.Matches(msg):
		cmd := p.CycleSort()
		a.setStatusRow("sort by "+p.Options().SortLabel()+" (S reverses)", lvlInfo)
		return a, cmd
	case k.Reverse.Matches(msg):
		cmd := p.ReverseSort()
		dir := map[bool]string{true: "descending", false: "ascending"}[p.Options().Desc]
		a.setStatusRow("sort by "+p.Options().SortLabel()+" ("+dir+")", lvlInfo)
		return a, cmd
	case k.Search.Matches(msg):
		return a, a.beginSearch()
	case k.Refresh.Matches(msg):
		return a, a.refreshBoth()
	case k.Sources.Matches(msg):
		return a, a.openSources()
	case k.New.Matches(msg):
		return a, a.openNewMenu()
	case k.Mkdir.Matches(msg):
		return a, a.beginMkdir()
	case k.Copy.Matches(msg):
		if p.InArchive() {
			return a, a.beginExtract(false) // copying out of an archive = extracting
		}
		return a, a.beginTransfer(ops.Copy)
	case k.Move.Matches(msg):
		return a, a.beginTransfer(ops.Move)
	case k.Rename.Matches(msg):
		return a, a.beginRename()
	case k.Delete.Matches(msg):
		return a, a.beginDelete()
	case k.Edit.Matches(msg):
		return a, a.beginEdit()
	case k.EditWith.Matches(msg):
		return a, a.beginEditWith()
	case k.Properties.Matches(msg):
		return a, a.openProps()
	case k.View.Matches(msg):
		return a, a.openViewerFor(p)
	case k.Extract.Matches(msg):
		return a, a.beginExtract(false)
	case k.ExtractAll.Matches(msg):
		return a, a.beginExtract(p.InArchive())
	case k.Zip.Matches(msg):
		return a, a.beginZip()
	case k.Video.Matches(msg):
		return a, a.beginVideo()
	case k.Packages.Matches(msg):
		if a.pkgFileUnderCursor(a.ActivePanel()) {
			return a, a.openPackageFile()
		}
		return a, a.openPackages()
	case k.OpenExt.Matches(msg):
		return a, a.openExternal()
	case k.OpenWith.Matches(msg):
		return a, a.openWith()
	case k.Menu.Matches(msg):
		return a, a.openMenu()
	case k.Bookmarks.Matches(msg):
		return a, a.openBookmarks(0, "")
	case k.Bookmark.Matches(msg):
		return a, a.bookmarkHere()
	case k.Storage.Matches(msg):
		return a, a.showStorage()
	case a.focus && k.Preview.Matches(msg):
		// focus mode only: the preview pane (the panels have no p key)
		return a, a.togglePreview()
	case a.focus && k.GoTo.Matches(msg):
		// focus mode only: the panels' Ctrl+G equivalent, a typed
		// local folder or remote location (see focus.go)
		return a, a.openGoTo()
	case k.Cancel.Matches(msg):
		// Esc never stops a background task. A task is work the user has
		// already started and may be waiting on, so ending it has to be a
		// deliberate act in the place that lists tasks (c in the task view,
		// c in a progress window, or ^C as an explicit interrupt) — not the
		// key that closes things and dismisses messages. Before this, leaving
		// a progress window and then pressing Esc again to clear the
		// notification silently killed the job that had just been left.
		if p.Loading() && p.CancelLoad() {
			return a, nil // the cancelled load reports itself
		}
		if p.InArchive() {
			return a, p.LeaveArchive()
		}
		// nothing to cancel: just clear the status line (done above)
	}
	return a, nil
}

// layout distributes the terminal size between the panels.
func (a *App) layout() {
	ph := a.height - 3 // title, status, footer
	if ph < 0 {
		ph = 0
	}
	if a.focus {
		// Only the visible panel is resized: the hidden one keeps the size
		// it has in two-pane mode, so its cursor and scroll offset are not
		// clamped and it looks exactly as before when both are shown again.
		a.panels[a.active].SetSize(a.focusPanelWidth(), ph)
		return
	}
	lw := a.width / 2
	a.panels[0].SetSize(lw, ph)
	a.panels[1].SetSize(a.width-lw, ph)
}

// View renders the whole screen.
func (a *App) View() string {
	if a.quitting {
		return ""
	}
	if a.width == 0 || a.height == 0 {
		return "Starting TwinPane…"
	}
	if a.width < minWidth || a.height < minHeight {
		msg := fmt.Sprintf("Terminal too small (%dx%d)\nneed at least %dx%d", a.width, a.height, minWidth, minHeight)
		return lipgloss.Place(a.width, a.height, lipgloss.Center, lipgloss.Center, msg)
	}

	var body string
	switch {
	case a.showHelp:
		body = a.helpView(a.height - 3)
	case a.tasks.showing:
		body = a.taskViewRender(a.height - 3)
	case a.trashScr != nil:
		body = a.trashViewRender(a.height - 3)
	case a.pkgScr != nil:
		body = a.pkgViewRender(a.height - 3)
	case a.actView != nil:
		body = a.activityRender(a.height - 3)
	case a.viewer != nil:
		body = a.viewerRender(a.height - 3)
	case a.advancedSearch != nil:
		body = a.advancedSearchRender(a.height - 3)
	case a.search != nil:
		body = a.searchViewRender(a.height - 3)
	case a.bulk != nil:
		body = a.bulkView(a.height - 3)
	case a.folderSize != nil:
		body = a.folderSizeViewRender(a.height - 3)
	case a.comparison != nil:
		body = a.comparisonViewRender(a.height - 3)
	case a.focus:
		body = a.focusView(a.height - 3)
	default:
		body = lipgloss.JoinHorizontal(lipgloss.Top,
			a.panels[0].View(a.theme, a.active == 0),
			a.panels[1].View(a.theme, a.active == 1))
	}
	screen := strings.Join([]string{a.titleView(), body, a.statusView(), a.footerView()}, "\n")
	if a.live != nil && !a.showHelp {
		// The live progress window floats above the panes (and above the
		// task screen it may have come from), like the Settings window: the
		// screen behind stays visible, dimmed, and returns unchanged when it
		// closes. Notifications are drawn on top of it below.
		screen = overlay(screen, a.liveView(), a.width, a.height, a.theme.Backdrop)
	}
	if a.showSettings && !a.showHelp {
		// The settings window floats above the panes (and anything else
		// behind): the directory stays visible, dimmed by the backdrop,
		// exactly like the dialogs. A dialog opened from the screen is
		// composited on top below.
		screen = overlay(screen, a.settingsView(), a.width, a.height, a.theme.Backdrop)
	}
	if a.props != nil && !a.showHelp {
		screen = overlay(screen, a.renderProps(), a.width, a.height, a.theme.Backdrop)
	}
	// The notification is drawn over the Settings window and the properties
	// card: both report results of their own (reloading keybinding.json from
	// its row, applying permissions) and the corner note is where the user
	// looks for the answer. A dialog still covers it, and pauses its
	// countdown, because a dialog owns the keyboard until it closes.
	screen = a.withNotice(screen)
	if a.dialog != nil {
		return overlay(screen, a.renderDialog(a.dialog), a.width, a.height, a.theme.Backdrop)
	}
	return screen
}

func (a *App) titleView() string {
	badge := a.theme.TitleBadge.Render("TwinPane")
	side := "left"
	if a.active == 1 {
		side = "right"
	}
	ver := ""
	if a.opts.Version != "" {
		ver = " " + a.opts.Version
	}
	hidden := "hidden: off"
	if a.showHidden {
		hidden = "hidden: shown"
	}
	where := "active: " + side + " panel"
	if a.focus {
		where = "focus · " + side + " panel"
	}
	right := a.theme.TitleText.Render(fmt.Sprintf("%s · %s ", hidden, where))
	if lipgloss.Width(badge+a.theme.TitleText.Render(ver))+lipgloss.Width(right) >= a.width {
		right = a.theme.TitleText.Render(fmt.Sprintf("active: %s ", side))
	}
	left := badge + a.theme.TitleText.Render(ver)
	gap := a.width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return ansi.Truncate(left, a.width, "")
	}
	return left + strings.Repeat(" ", gap) + right
}

func (a *App) statusView() string {
	text, st := a.status, a.theme.StatusInfo
	if n := a.notice; n != nil && text != "" && text == n.msg {
		// The pop-up is showing this very message: printing it a second time
		// underneath (and cut short) is exactly the duplicate to avoid.
		if _, _, _, _, ok := a.noticeRect(); ok {
			text = ""
		}
	}
	switch {
	case text == "":
	case a.statusErr:
		st = a.theme.StatusErr
		text = "✗ " + text
	case a.statusLevel == lvlOK:
		st = a.theme.StatusOK
		text = "✓ " + text
	case a.statusLevel == lvlWarn:
		st = a.theme.StatusWarn
		text = "! " + text
	}
	if text == "" {
		text = a.taskCountText()
	}
	if a.viewer != nil && text == "" {
		text = a.viewerPosition()
	}
	if a.props != nil && text == "" && a.props.info != nil {
		text = a.props.info.Path
	}
	if text == "" {
		if p, ok := a.pathRowText(); ok {
			// pathRowText sanitizes the path itself: the marquee measures
			// exactly the string it draws.
			return st.Render(a.pathRow(p))
		}
	}
	text = fsys.SanitizeName(text)
	return st.Render(fitWidth(" "+text, a.width))
}

// pathRow renders the full path on the status row. A path that fits is drawn
// as it is; one that does not is scrolled rather than cut, sliding left and
// coming back in from the right after a short gap, so every part of it is
// readable at some point. Only this row scrolls: a message, a task count or
// the viewer's position is always shown whole, and truncated at the end.
func (a *App) pathRow(text string) string {
	whole := " " + text
	if ansi.StringWidth(whole) <= a.width {
		return fitWidth(whole, a.width)
	}
	loop := []rune(text + strings.Repeat(" ", pathScrollGap))
	if a.width <= 0 || len(loop) == 0 {
		return ""
	}
	off := a.pathScrollOff % len(loop)
	var b strings.Builder
	used := 1
	b.WriteByte(' ')
	for i := 0; used < a.width; i++ {
		r := loop[(off+i)%len(loop)]
		w := ansi.StringWidth(string(r))
		if used+w > a.width {
			break
		}
		b.WriteRune(r)
		used += w
	}
	if pad := a.width - used; pad > 0 {
		b.WriteString(strings.Repeat(" ", pad))
	}
	return b.String()
}

// toggleHidden flips the one hidden-files setting and applies it to both
// panels at once. Each panel keeps its cursor entry (or the nearest
// neighbour if that entry is now hidden) on the same screen row.
func (a *App) toggleHidden() tea.Cmd {
	a.showHidden = !a.showHidden
	message := "hiding hidden files in both panels (h shows them)"
	if a.showHidden {
		message = "showing hidden files in both panels (h hides them)"
	}
	level := lvlInfo
	if a.settingsPath != "" {
		if err := settings.Save(a.settingsPath, a.currentPrefs()); err != nil {
			a.settingsErr = err
			message += "; not saved: " + errText(err)
			level = lvlWarn
		} else {
			a.settingsErr = nil
		}
	} else if a.settingsErr != nil {
		message += "; not saved: " + errText(a.settingsErr)
		level = lvlWarn
	}
	a.setStatusRow(message, level)
	return tea.Batch(a.panels[0].SetShowHidden(a.showHidden), a.panels[1].SetShowHidden(a.showHidden))
}

func fitWidth(s string, w int) string {
	if ansi.StringWidth(s) > w {
		return ansi.Truncate(s, w, "…")
	}
	return s + strings.Repeat(" ", w-ansi.StringWidth(s))
}
