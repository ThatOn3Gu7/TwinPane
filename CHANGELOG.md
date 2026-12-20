# Changelog

All notable changes to TwinPane. Versions follow `MAJOR.MINOR.PATCH`; release
tags are `vMAJOR.MINOR.PATCH`. The release workflow publishes the section of
the tagged version as the release notes, so every release needs an entry here.

The complete description of every feature is in
[docs/USER_GUIDE.md](docs/USER_GUIDE.md).

## [Unreleased]

Locked archives are no longer a dead end. Opening or extracting an entry of
a password-protected ZIP (or 7Z/RAR) now asks for the password in a dialog
that hides what you type, keeps it in memory for the session only, and asks
again — saying it was rejected — when it does not open the archive. Nothing
is extracted before a password works: the destination folder is not even
created, so a retry starts clean, and `Esc` in the prompt gives up and
extracts the entries that are not locked instead. Traditional ZIP encryption
(the kind `zip -P` and most tools write) is decrypted by TwinPane itself, so
it needs no extra program; WinZip AES and 7Z/RAR are handed to 7-Zip when it
is installed. Browsing a locked archive lists its names as before, and the
status line now says how many entries need a password.

Long jobs no longer hold the screen. A compression (`z`) or a video conversion
(`V`) now asks whether you want to watch it or let it run in the background,
and the progress window it opens can be left at any time with `Esc` — the job
keeps going, says so in a notification and stays in the task list (`t`), where
`⏎` opens the same window again, bar and summary included. Only `c` stops a
job, in the window and in the task list. Converting several marked videos is
now a batch: one job and one output file per video instead of a single joined
file, so a failure in one cannot take the others down.

`Esc` no longer stops a running task **anywhere**: it closes dialogs and
progress windows, dismisses notifications and leaves archives, and a task ends
only when it finishes or when you cancel it on purpose — `c` in the task list,
`c` in its progress window, or `Ctrl+C`.

Those jobs now outlive TwinPane itself. A compression (`z`) and a video
conversion (`V`) run in a worker process of their own, so quitting — `q`,
`Ctrl+C`, a closed terminal or a crash — leaves them running: the archive is
still written, and the next start reports how it went. Each job keeps one
small file in the configuration folder (`$TWINPANE_CONFIG_DIR/jobs/`, default
`~/.config/twinpane/jobs/`), which is how a later start finds it. Only work
that can still *ask* you something (a conflicting copy, a disk that is filling
up, a delete confirmation) keeps the screen, because that question needs a
screen to be asked on.

Leaving now asks first. `Q` — or `Ctrl+C` where it means leave — with any task
still running opens one question with three answers: **Leave it running** (the
job continues in its process and the next start reports how it ended), **Stop
it and leave** (every task stops at its next safe point and TwinPane waits for
them) and **Stay**. The question names the running tasks with their state and
progress, follows them as they finish, and never offers "leave it running" for
work that cannot outlive the screen. With nothing running, `Q` still leaves at
once.

### Changed
- **Quitting no longer waits for a long job.** `q` while only a compression or
  a conversion is running leaves at once and the status row says the job keeps
  running; a copy, move or delete still refuses to quit, since those can ask a
  question in the middle of the work.
- **The next start reports what you left behind.** A job still running is
  adopted into the task list with a live bar and a working `c`; one that
  finished while TwinPane was closed is recorded in the history and reported
  with its result; one whose worker was killed (crash, power cut) is recorded
  as `INTERRUPTED` instead of staying "running" forever.
- **The job window says the promise out loud.** The compression and conversion
  windows now state that the job runs in its own process, so it survives
  quitting TwinPane and reports its result on the next start.
- **You are never closed over a task.** Every way out goes through the same
  question: `Q` from the panels and `Ctrl+C` from the viewer, properties,
  search, bulk rename or advanced search. `Ctrl+C` keeps its other job — while
  something runs it interrupts the latest task (it never exits over work), and
  it leaves without a question only when nothing is running.
- **The question follows the work.** It lists each running task with its state
  and progress, drops the ones that finish while it is open, and moves its
  focus with the choices it still has: Enter leaves a job that can be left,
  stays where it cannot, and quits once nothing runs — so Enter never stops
  work by accident.
- **A `Ctrl+C` outside the key loop no longer kills TwinPane.** While an editor
  or the viewer has the terminal, `Ctrl+C` stops that program and TwinPane
  carries on with the terminal restored, instead of dying with the terminal
  left in raw mode.
- **A long job asks where its progress should go.** After `z`'s dialog or `V`'s
  dialog, Enter watches it (as before) and `b` runs it in the background with
  the progress in the status row. `Esc` cannot lose the work: it takes the
  watching default, exactly like the prompt a large copy already asks.
- **The progress window can be left.** `Esc` (or `q`) closes it and the job
  keeps running; a notification names it and points at the task list (`⏎`
  re-opens the window, finished or not). The summary of a finished job is still
  re-openable, so a result cannot be lost by closing the window too early.
- **`c` cancels, `Esc` leaves.** The old window cancelled on `Esc` and kept the
  job on screen while it stopped; the two promises are now separate keys, and
  the window says both. `t` opens the task list from the window.
- **Several videos are a batch, not a join.** Marking several videos and
  pressing `V` converts each one on its own: one task, one progress window and
  one output file per video (`holiday.small.mp4`, `second.small.mp4`, numbered
  `-2`, `-3` when a name is taken), named after each source. Repackaging still
  works on one file at a time. A batch cannot be joined any more; the concat
  demuxer is gone with it.
- **`Esc` never kills a task.** It used to cancel the latest background task
  from the panels, so the sequence *leave a progress window with `Esc`, press
  `Esc` again to clear the notification* silently killed the job that had just
  been sent to the background. Esc now only closes and dismisses; cancelling is
  deliberate (`c` in the task view, `c` in the window, `Ctrl+C`), so a task
  runs to the end otherwise. The notification also stops holding Esc back while
  something runs, since Esc cannot disturb it any more.
- **Leave and Cancel are two buttons.** The progress windows of `z` and `V`
  used to put both promises into one highlighted label; they are now a neutral
  **Leave it running (Esc)**, which is the highlighted default, and a separate
  **Cancel (c)**, which is the only control that stops the job.
- **Compression windows are per job too.** Two archives (or an archive and a
  conversion) can run at once; each has its own window, its own progress and
  its own summary, and leaving one does not touch the other.

- **The README logo is animated.** The header shows
  `assets/twinpane-logo-animated.svg`: a file is written from one pane into
  its twin while the status line fills and focus hands over, then it travels
  back — a seamless 12 s loop that holds its first frame under
  `prefers-reduced-motion` and switches ink with `prefers-color-scheme`, so
  one self-contained file (no script, no external font) serves both README
  themes. The static wordmarks stay in `assets/`.

## [0.11.0]

Every key TwinPane uses is now listed in `keybinding.json` and can be changed
there — the panels, the overlays, the menus, the dialogs and the text fields.
Defaults do not move: an untouched installation behaves exactly as before, and
a missing file is written with the complete default list on first start.
Settings → *Appearance* also grew from three theme presets to eleven, three of
them built for light terminals, again without changing the default look.
Deleting is now reversible everywhere — including Termux, which has no trash of
its own — because TwinPane keeps the trash itself, with a screen (`T`) to put
things back and a retention that cleans up on its own.

### Added
- **Installing system packages (`I`).** `I` on a package file (`.deb`,
  `.rpm`, `.pkg.tar.*`, `.apk`, `.msi`/`.exe`, AppImage) installs that file;
  `I` anywhere else opens the **Packages screen**, which lists the installed
  packages with a filter and remove, and searches the repositories by name with
  install, a list refresh and an upgrade. Every action is first a plan: the
  exact command lines, numbered, with the elevation program in front of the
  ones that need it and the full path of each program, and nothing runs until
  that plan is confirmed — there is no "always allow" and no remembered
  answer. TwinPane runs the system's own package manager (apt/dpkg, pacman,
  dnf/rpm, apk, Termux `pkg`, `msiexec`), detected from os-release and the
  programs on `$PATH`, and never writes to a system directory itself. An
  AppImage is copied to `~/Applications` with no elevation; a package file
  that does not belong to the system is refused with the reason. A confirmed
  action is an ordinary background task — in the task list, cancellable,
  watchable with `w`, reported as one notification when it ends — and leaving
  the screen with `Esc` does not cancel it. The password prompt of `sudo`,
  `doas` or `pkexec` appears in the task's output, because TwinPane keeps the
  terminal.

- **Video conversion with FFmpeg (`V`).** A video file under the cursor — or a
  marked set, joined into one — opens a small dialog with three choices:
  **Shrink** re-encodes to H.264/AAC at one of three qualities and, if asked,
  caps the longest side at 1080, 720 or 480; **Repackage** copies the existing
  streams into an MP4 with its index first (faststart) without touching the
  picture, which is what a phone recording usually needs before sharing it.
  The result is a new file (`holiday.small.mp4`, or `holiday.mp4` for a
  repackage), written as a temporary file and published only on success, so a
  cancel or a failure leaves nothing behind and never changes the original;
  the dialog, the progress window, the task list and the notification are the
  ones compression already uses, and the summary tells you how much smaller the
  file got. FFmpeg (`ffmpeg`, plus `ffprobe` when it is there) is used when it
  is installed — `pkg install ffmpeg` in Termux — and Settings → *Video* shows
  what was found, remembers the default mode, and points the program at a
  specific build by path. Anything that is not a video file is refused with
  the reason, and `V` is offered in the hint bar and the action menu only where
  it applies.
- **A trash of its own, so a delete can be undone.** `d` / `F8` / `Delete` now
  *moves* the item into a trash TwinPane keeps (`$XDG_DATA_HOME/twinpane/trash`,
  usually `~/.local/share/twinpane/trash`; `%LOCALAPPDATA%\TwinPane\trash` on
  Windows) instead of removing it, and `T` opens that trash. Every line names
  the item, the folder it came from and its age and size; `r` / `Enter` puts it
  back where it came from — or in the other panel under `report (2).txt` when
  the name is taken, because a restore never overwrites — while `d` deletes one
  item for good and `x` empties everything, each behind the usual confirmation
  and reported as one notification. The move is a rename, so it is instant and
  nothing is copied. This works on Termux, desktop Linux, other distributions,
  macOS and Windows alike: the desktop's own trash is gone, one store behaving
  the same everywhere and carrying the retention with it.
- **A long path scrolls instead of being cut.** The row above the hint bar
  names the file or folder under the cursor, and a path deeper than the
  terminal is wide used to end in `…`, hiding the part that tells you where you
  are. It now walks: it rests at its start for a second, slides a column at a
  time, and comes back in from the right after a short gap, looping for as long
  as the path is on screen. Only that row moves — a message, a task count or
  the viewer's position always takes the row whole and stops the walk — and a
  path that fits is still drawn still. Nothing is scheduled while it does not
  need to scroll, so an idle TwinPane does no work for it.
- **Retention that needs no daemon.** Items older than **29 days** are removed
  at start-up and every six hours while TwinPane is open; Settings → *Trash* →
  **Keep deleted items for** sets it (1–365 days), and lowering it prunes at
  once. A row underneath shows what the trash holds now and opens the screen on
  `Enter`. The trash may not take more than a tenth of the free space of its
  filesystem — the oldest items go first — and `TWINPANE_TRASH_CAP` sets a
  different cap in bytes for one run. A sweep that removed something says so
  once ("Removed 1 item older than 29 days"); one that found nothing is silent.
- **The trash is kept out of the way.** Its folder lives in the data directory
  where the user guide says it is, but the panels never list it, the search
  never walks into it, and a startup folder, Go to or bookmark that points at
  it lands in the folder above with a note that `T` is the way in. Deleting it
  from the panels is refused — the Trash screen is the one place that knows what
  the items are and can restore them. If it disappears anyway (`rm -rf`, a sync
  tool), the trash is created again the next time it is used and the next start
  says so once, because an empty screen with no word would look like TwinPane
  lost the items; a first start stays quiet. Items left in the folder without a
  record — the leavings of a crash — are cleared by a sweep instead of holding
  their space forever, and emptying the trash empties the folder the same way.
- **`T` for the trash, `t` for the tasks.** The two screens have separate
  sections in `keybinding.json` (`trash.*` and the task list's own names), and
  the bindings were chosen so the old `t` keeps its meaning: the trash is the
  capital of the same letter, and the help screen shows it in *File
  operations*.
- **Custom key bindings.** `keybinding.json` lives next to `settings.json`
  (`$TWINPANE_CONFIG_DIR`, default `~/.config/twinpane`). It names every action
  (`browse.copy`, `viewer.wrap`, `tasks.close`, `input.backspace`, …), grouped
  by the screen it belongs to, with its default keys, so the whole key map can
  be read in one place. A list replaces an action's keys, the first key is the
  one the hint bar shows and a tap sends, `[]` switches the action off, and an
  action left out keeps its default. Names the parser cannot use, keys that do
  not exist and two actions of one screen asking for the same key are reported
  on the status line and in the activity log while the rest of the file still
  applies; closing actions and quitting always keep a key. A damaged or
  newer-version file is announced, never overwritten, and TwinPane starts on
  the defaults.
- **Hints in the file.** Every binding is written under a `//` comment that
  says where the key is used (the panels, a dialog, the file viewer, a text
  field, the task list, …) and what pressing it does, so the file doubles as a
  guide for someone who has never seen TwinPane. The hints are documentation
  only: they are skipped when the file is read, you may add comments of your
  own, and a file without any comments (from an older version or written by
  hand) is filled in with the full list and the hints once, keeping every key
  set.
- **Live everywhere.** The panels, help screen, hint bar, action menu, dialogs,
  overlays and text fields all read the active set, so a rebound key works and
  the old key stops; labels are drawn from the same set, and a hint or menu row
  tapped on a touch screen sends the configured key.
- **More themes.** Settings → *Appearance* cycles through eleven presets
  instead of three: `default`, `green`, `amber`, `violet`, `cyan`, `rose`,
  `sand`, `mono`, `light`, `daylight` and `plum`. The first eight are dark
  themes like the original; the last three are built for a light terminal, with
  dark text, soft borders and deeper outcome colours so nothing disappears on a
  white background. A preset now only chooses its accent and cursor colour, so
  every theme keeps the same greys and outcome colours, the default is
  pixel-for-pixel what it was, and the choice still repaints the whole UI at
  once.
- **Settings → Keys.** A row that names the file and its state (all defaults,
  how many keys differ, or why the file could not be used) and reloads it on
  `Enter`, without a restart, reporting the result in a notification (and in
  the activity log). There is deliberately no key editor in the interface.
- **Every answer to what you did is a notification.** Copy, move, delete,
  extract, compress, cloud operations and the failures of a remote ("Google
  Drive: no such host"), renames and new files, folder-size scans, opening or
  sharing a file with another app, bookmarks, the copied path, a finished edit,
  cleared tasks, the number of runs the history keeps, the focus toggle and a
  reload of `keybinding.json` all report in the pop-up — and only there, so the
  same outcome is never printed twice, once in the box and once, cut short, on
  the row underneath it. Refusals count too: nothing to copy, `..` cannot be
  deleted, a folder cannot be opened with another app, 7-Zip is missing. What
  stays in the row is state rather than news — progress, mode notes,
  navigation, filter labels and counts. The split is compile-enforced: the old
  `setStatus` is gone, so every message has to say which surface it belongs to.
- **A retry replaces the box instead of leaving the old answer under it.**
  Pressing a failing key again — a remote without a network, a folder that
  cannot be listed — used to raise the first failure in the pop-up and print
  the second as bare text under it, so two attempts read as three messages.
  Repeated and back-to-back results now replace each other in the same box,
  and pressing the same key five times gives one box, not five lines. The
  choice does not depend on the terminal's width either: before, a message
  switched between the box and a bare line depending on how many columns the
  window had.
- **Nothing is cut off any more.** The status line is one row and silently
  truncated what did not fit — which was usually the part that explained
  something: "… put the cursor on an item and press c", the name in
  `keybinding.json` that has to be fixed, the whole reason a damaged file was
  not used. A note too wide for the row now moves into a notification as well,
  and the row goes back to naming the entry under the cursor. The problems
  found at start-up (settings, history, key bindings) arrive as one
  notification with a line each instead of a single run-on row.
- **The box fits the screen.** It is drawn wherever the interface is drawn and
  shrinks to three rows on a short terminal, so a result never degenerates into
  a bare line at the bottom on a small or zoomed screen; below the interface's
  own minimum the status row carries it.
- **A tap unfolds a long message.** A notification still stays a corner note,
  five wrapped lines with "…", but tapping it now unfolds the whole text: the
  box widens (up to 84 columns) and grows to the height it needs, so a long
  error can be read in place. A message that already fits keeps its size, a tap
  outside folds it back, and the countdown still stops while the message is
  being read.

### Fixed
- **An audit of the whole program, acted on.** A deletion that arrived in the
  same nanosecond as another could fail on an id clash — ids are now handed out
  atomically and a clash is answered with a new id instead of an error. A crash
  while removing an item from the trash left a data folder nothing pointed at;
  the record is now claimed before the item is deleted and the next sweep
  finishes an interrupted removal. The trash refused neither itself nor the
  folder that contains it, so a delete of `~/.local/share` planned a "move to
  the trash" that could only fail at the rename; both are refused with a reason
  now, and the item's own filesystem is the one checked. 7-Zip's output pipes
  could keep an extraction or a compression waiting forever when a helper
  inherited them; the readers are released after a couple of seconds now.
  Restoring, deleting and emptying run in the background instead of on the key
  press, so a restore from another filesystem no longer freezes the interface,
  and two of them cannot run at once. A sweep that was still running could be
  started again by every key press; it is one at a time now.
- The directory comparison no longer scans every error for every entry: with a
  tree full of unreadable folders it was quadratic. The nearest failed folder
  is still what an entry reports, so what it says is unchanged.
- `docs/TEST_RESULTS.txt`, a leftover log from an old branch reconciliation,
  is gone; the changelog and the guides are the record.

### Changed
- **The panel's path row reads like a shell prompt.** A folder inside your home
  shows as `~/projects/aurora` rather than `/home/you/projects/aurora`, so the
  part that tells you where you are is not the part that gets cut off on a
  narrow terminal. Only the row changes: the panel keeps the full path, and so
  do errors, the clipboard, Go to and the title.
- **The README shows the program instead of drawing it.** The hand-drawn
  terminal in the introduction is replaced by `assets/demo.gif`, which shows
  two panels, marking and copying, deleting to the trash and restoring, hidden
  files and search — recorded from the built binary by
  `scripts/demo/record_demo.py` against a throwaway home folder. Re-record it
  with the same script after a visible change instead of hand-editing it.
- **The render path stopped re-walking the listing.** The panel's entry count,
  the selection count and the selected-size total are computed in one pass and
  cached until the listing or the selection changes, and the hint bar asks for
  numbers instead of building the selected entries: a large folder no longer
  pays several full scans per frame. Sorting lower-cases each name once instead
  of twice per comparison, and the search ranks each match once.
- Deleting is no longer permanent by default on **Termux** or **Windows**. The
  confirmation reads "Move … to the trash?" wherever the item is on the trash's
  own filesystem, and the red **PERMANENTLY** wording is kept for the cases
  that cannot be undone — an item on another filesystem (USB drive, tmpfs), a
  trash folder that cannot be written, no home directory — together with the
  reason and, for folders or several items, the typed `delete`.
- The freedesktop.org trash (`~/.local/share/Trash`, `~/.Trash` on macOS) is
  replaced by TwinPane's own store. Nothing that was already in the desktop
  trash is touched or migrated; it stays with the desktop.
- The browse key map, the focus-mode toggle, the preview pane and Go to are
  bindings now instead of hard-coded key strings, and the activity log records
  the action's name rather than the old key.
- The focus-mode toggle and a key binding reload report themselves in a
  notification instead of the status line, because their text names the way
  back or the thing to fix, which is the part a narrow row cuts. One outcome is
  one message for everything else too, including refusals; only state that is
  read while working (progress, mode notes, navigation, counts) is left in the
  row, and only while it fits there.
- A notification is drawn over the Settings window and the properties card (a
  dialog still covers it and pauses its countdown), so the answer to a row
  pressed inside one of them is visible where it is looked for, and a tap lands
  on it.
- `Esc` closes a pinned notification only where it means nothing else: a
  running load, an active task and an open archive keep it, and the box says
  "tap outside resumes" instead of promising a key it cannot deliver.
- A theme preset now only picks its accent and cursor colour; the greys,
  borders and outcome colours come from a shared scheme, so one preset cannot
  end up unreadable on the background it was meant for. The path a dialog
  shows takes the preset's cursor colour, so it is no longer blue in `green`
  and `amber`; `default` is unchanged.
- The help screen, hint bar and action menu take their labels from the active
  file; the defaults (`c/F5`, `m/F6`, `Esc`, `^L`, `Space`, `PgUp`, …) are
  unchanged.
- `internal/keybinding` is a new package with no UI code; `docs/ARCHITECTURE.md`
  describes the registry, the parser and the loader.

## [0.10.0]

A settings screen for every preference, notifications for results, one Tasks
screen that carries the persistent operation history, a floating "stay and
watch" window, and an activity log for troubleshooting — plus focus mode,
per-panel navigation history, read-only previews of remote text files, and New
file with a searchable format catalogue. Existing keys, files and behaviour are
unchanged; the operation history still lives in the Tasks screen.

### Added
- **Settings screen.** `F9`, `Ctrl+S` and **Settings…** in the TwinPane action
  menu (`M`, or a tap on the badge) open one floating window over the panes —
  the directory behind stays visible, dimmed by the backdrop, exactly like the
  dialogs — with a blank line between its sections and every durable
  preference: startup folders and which panel starts focused, focus-mode
  preview, hidden files, the default sort key/direction/directories-first, the
  notification corner and duration (2–10 s), the theme presets (`default`,
  `green`, `amber`), the preferred editor and editor tips, mouse input, the
  viewer's line wrapping and line numbers, the compression default format and
  level, the operation-history retention, and the activity log's mode and
  retention. It keeps the help-style interaction (keyboard and mouse, its own
  hint bar, scroll when the window is smaller than the list, `?` help over it)
  and shrinks with the terminal. Changes apply live wherever they can — sort,
  hidden files, theme, viewer defaults for the next file, notification settings
  for the next pop-up — and are written atomically to `settings.json` on every
  change, extending the existing preferences file: ordinary saves still refuse
  to overwrite a damaged or newer-version file, and the screen announces one at
  the top with `r` (confirmed with `y`) as the intentional recovery that writes
  fresh defaults. Startup folders, the starting panel and the mouse apply at the
  next start; session sorts (`s`/`S`) are still never saved. All flags and
  environment variables keep their precedence (`--no-mouse`,
  `TWINPANE_NO_MOUSE`, `--no-editor-tips`), and `Ctrl+S` was unused before
  (copy is `Ctrl+C`, move `Ctrl+M`), so no existing control changed.
- **Notifications.** Results are reported by a small, self-erasing pop-up in a
  corner of the panel area instead of a single line at the bottom of the
  screen: copy, move and delete results (including background tasks), archive
  extraction and compression, cloud file operations, reviewed directory plans,
  renames, folder-size scans and finished edits. Each kind has its own colour
  and icon (`✓` success, `!` warning, `✕` error, `ℹ` information) that the
  border and heading share, and the pop-up closes by itself after four seconds
  (Settings → *Notifications → Duration*, 2–10 s). The countdown is drawn into
  the bottom border itself — a heavy line that drains from right to left — so
  the pop-up needs no separate progress row and stays small. A tap pins it: the
  countdown stops and it stays until `Esc` closes it or a tap elsewhere
  releases it, so a long message can be read at leisure; the countdown then
  carries on from where it stopped. A second tap on a pinned notification about
  a background task opens that task, and the pop-up never takes the keyboard:
  panels, dialogs, the task list and the live progress window keep working while
  it is shown. The heading is a short name for the operation and its outcome —
  `Copy completed`, `Delete partially completed`, `Extract cancelled`,
  `Scan failed`, `Copying in the background` — and the result message, followed
  by its details, sits inside the box, where it wraps over as many lines as it
  needs. Prompts, refusals, progress, navigation notes and mode toggles stay in
  the status line, where they describe what to do next. Only one notification is
  shown at a time (a newer result replaces the older one, a repeated one
  restarts its countdown), and its countdown pauses while a dialog covers it.
- **Focus mode.** `Ctrl+O` (also `M` → **Focus mode**, the `^O` hint chip and a
  tap on the TwinPane badge) shows one panel at the full width of the terminal.
  `Ctrl+O` is a plain Ctrl-only key event, so it needs no enhanced terminal
  keyboard protocol (it works in Termux and with Gboard); `Ctrl+F` still pages
  down. It is a presentation switch: both panels stay loaded, and the hidden one
  keeps its folder, cursor, scroll position, selection, sort order, source and
  navigation history — it is never resized, so leaving focus mode restores the
  exact two-pane view. `Tab` switches which panel is shown. The extra width adds
  a `Type` column and a breadcrumb title row with a source badge (`LOCAL`, the
  remote's name or the archive), and on terminals of at least 100×18 a details
  pane beside the list (38% of the width, at most 64 columns, list at least 50)
  with the entry's metadata and a bounded preview of local text files
  (64 KiB / 400 lines; binary and oversized files are described instead). `p`
  toggles the pane, the wheel scrolls it, `Ctrl+G` goes to a typed local folder,
  `~/path` or remote location, and `c`/`m` open a destination chooser — the
  hidden panel's folder first, then the folders used earlier in the run —
  before the ordinary validation, confirmation, conflict handling and
  background task.
- **Back and forward through each panel's history.** `[` / `]` (also
  `Alt+←` / `Alt+→`) step through the folders a panel has visited during this
  run: local folders, archives (including the folder browsed inside them) and
  rclone remotes. Each panel has its own history, the cursor and the scroll
  position come back with the folder, and up to 100 steps are kept. History is
  session-local and separate from the bookmarks: nothing is saved. Locations are
  stored as typed entries (local, archive, remote with its source), so returning
  to a remote reconnects to that remote and a local folder that looks like an
  rclone target is never mistaken for one. A location that disappeared is
  skipped with a note in the status line; a step whose load fails is put back
  for a retry; a new navigation drops the forward entries. The hint bar shows
  `[`/`]` only when a step exists, and the `M` menu lists Back/Forward with
  their step counts.
- **Read-only preview of remote text files.** `Enter` / `v` on a text file of an
  rclone remote opens it in the regular viewer, with the same highlighting,
  wrapping, `/` search and scrolling. The preview is strictly read-only
  (editing and Open with are refused with an explanation and a hint to copy the
  file to a local panel), bounded by the viewer's 8 MiB limit (known-oversize
  files are refused before any transfer; unknown sizes are measured and cut),
  and streamed into a private temporary folder (`0700`, file `0600`) outside the
  browsed folder that is removed whether the read succeeds, fails or is
  cancelled. `Esc` interrupts the transfer; provider errors keep rclone's own
  message and are distinct from cancellation.
- **Advanced Search actions.** `Ctrl+A` in Advanced Search (filename and content
  mode) opens a menu for the selected result: inspect read-only, open with the
  default app, **jump to location** (closes the search, shows the result's
  folder in the panel and selects it), edit, open with, copy/move to the other
  panel, rename, copy path and delete. Copy, move, rename and delete reuse the
  panel workflows, including their conflict questions, trash and typed
  confirmations, cancellation and progress, and the results stay usable
  afterwards (moved and deleted entries are dropped, renamed ones follow the new
  name). Content results keep their line: inspection, the jump viewer and
  `n`/`N` start at the matched line. `Enter` on a folder result now opens that
  folder. The menu's letters exist only inside it, so they never clash with the
  query, the panels, `/`, the viewer, the editor or the dialogs, and no existing
  Advanced Search key changed. Copy path uses the terminal clipboard (OSC 52)
  and reports the path in the status line.
- **Background task experience.** The task screen (`t`) is a table: state
  (`RUNNING`, `WAITING`, `STOPPING`, `DONE`, `CANCELED`, `PARTIAL`, `FAILED`) as
  a glyph plus a word, a progress bar with item counts, size and elapsed time,
  and a label/value details table for the selected task that wraps long values,
  shortens paths from the left and scrolls. Columns are dropped from the end on
  narrow terminals and tasks become two-line rows below about 46 columns, so a
  phone stays readable. `⏎` or `w` opens a compact progress window floating over
  the panes (progress bar, counts, sources, target, current item, elapsed time
  and the result), sized to its content and scrolling inside itself on short
  terminals; `Esc` leaves the task running in the background, `c` cancels, `t`
  goes to the task list, and prompts are drawn over it. Copy, move and delete
  operations estimated at 256 MiB or 500 entries now ask whether to run in the
  background or to be watched — the estimate is a bounded walk
  (`ops.EstimateTransfer`, capped at 4000 entries) and a delete reuses its
  plan's counts, so small operations keep starting without a prompt. When a task
  is sent to the background a small notification in the corner shows what is
  running, its progress and `t` to see more; it never takes the keyboard, and a
  tap opens the task list.
- **Persistent operation history** (in the Tasks screen, `t`): every file
  operation — copy, move, delete (trash or permanent), rename (single, bulk and
  from the Properties dialog), new file, new folder, compress, extract,
  synchronization, permission changes and the remote/rclone operations — is
  recorded with its operation type, source and destination paths, affected
  items, start and finish times, duration, final status, result (including
  rclone's exit code), errors and counts. Records are grouped by application
  run: runs are listed newest first and operations inside a run newest first,
  and the history is still there after a restart. Statuses are DONE, PARTIAL,
  FAILED, CANCELED and INTERRUPTED; an operation TwinPane never saw finish (a
  kill, a crash, a power loss) is stored as interrupted and never claims success.
  Only operations are recorded — never navigation or other UI actions, and never
  one entry per progress update.
- **One Tasks screen.** The history is not a second screen and has no key of its
  own: `t` shows a single continuous list — active tasks with live progress, this
  run's finished tasks, then the operations of earlier runs under their own
  date/time headings, current run first and newest operation first inside a run.
  One cursor walks the whole list (`↑`/`↓`, the wheel, a click; `[`/`]` jump
  between runs), the details panel follows whatever row is selected, the list
  scrolls with the cursor kept in view and the scrollbar on its right edge, and
  the table folds into two-line rows on narrow terminals. Rows from earlier runs
  are read-only: `c`, `x`, `⏎` and `w` refuse them with an explanation, the
  footer lists only what the selected row can do, and clearing this run's
  finished tasks leaves the recorded history untouched.
- The history lives in `history.json` in the same configuration directory as
  `settings.json`. It is written atomically (temporary file, `fsync`, rename,
  mode 0600) under one mutex, so concurrent background tasks cannot corrupt it
  and records can be merged when two TwinPane windows run at once. Damage is
  handled by moving the file aside as `history.json.corrupt-<timestamp>`,
  reporting it and starting a fresh history; a file from a newer TwinPane is
  shown read-only and never overwritten. How many runs are kept is configurable
  (1–200, default 20) and saved in `settings.json`; `+`/`-` in the Tasks screen
  and **Operation history → Runs kept** in Settings change it and prune older
  runs immediately. The running session is never pruned, and the file is
  additionally bounded per run and by a size ceiling.
- **Activity log (`L`)**: a persistent record of what TwinPane did — navigation,
  dialogs, screens, tasks, file and remote operations, settings changes, warnings
  and errors, and every external command with its duration, exit code and
  result — in one append-only file, with category and level filters over the
  same entries. Passwords, tokens, API keys, URL credentials, `Authorization`
  headers and secret command-line flags are redacted before anything is written;
  text-field contents, search queries, clipboard contents, the editor's input
  and the environment are never recorded. Modes `actions` (default),
  `warnings`, `verbose` and `off`; rotation (1 MiB, three older files) and a
  30-day age limit; `--log`, `--log-mode`, `--log-size`, `--log-days`,
  `--no-log` and the `TWINPANE_LOG*` variables. The operation history is a
  separate record and still lives in the Tasks screen.
- **New file** (`n` → *New file…*, also Menu → *New file…*): creates an empty
  file in the active local folder. The file name is typed with or without an
  extension and carries an optional format: 238 predefined extensions in 15
  categories, searchable by extension, format name, description or category,
  plus any custom extension the user types. A typed extension is replaced by the
  chosen format, never stacked (`notes.md` with Markdown stays `notes.md`, never
  `notes.md.txt`), and a live `Creates: …` line shows the resulting name.
  Existing files and folders are never replaced (`O_EXCL`); conflicts, invalid
  names (empty, `.`, `..`, separators, control characters, over 255 bytes) and
  filesystem errors stay in the dialog with an explanation. Success refreshes
  the panel, focuses the new file and reports it in the status line.

### Changed
- **"Stay and watch" is a floating window.** The live progress view used to take
  the whole screen; it now floats over the panes like the Settings window — the
  directory behind stays visible (dimmed) and comes back untouched when it
  closes. It is sized to its content (progress bar, counts, sources, target,
  current item, elapsed time, then the result), scrolls inside itself with the
  scrollbar on its right border when the terminal is short, and wraps long paths
  after a separator. The hint bar shows a single `Esc close` chip for a finished
  task; `⏎` still closes it too.
- **The activity log viewer is grouped and readable.** Entries are grouped by
  application run under a rule that names the session and its span — `This
  session · 10:00–11:00 · 4 entries`, then `Today · 09:12 · 5 entries`,
  `Yesterday · …`, `Wed 4 Mar · …` — newest session first and newest entry first
  inside it. The rule is a separator, never a selectable row: `↑`/`↓` skip it,
  `⏎` opens the selected entry only, and the details pane follows the selection.
  The list has a themed scrollbar in the last column (a distinct glyph, never
  confused with the selection highlight), the settings/detail boxes are gone in
  favour of one thin rule above the details, and on a terminal narrower than 64
  columns each entry takes two lines — the message, then time, category and
  event — so nothing is cut off.
- **One visual language for search and analysis.** Live filename search (`/`),
  Advanced Search and folder-size analysis (`A`) now share the same bordered
  sections, aligned columns, selection highlight, scroll thumbs and status lines,
  and reflow instead of breaking on narrow or short terminals.
- **Advanced Search:** the query and progress live in their own bordered section;
  results (`Results · N`) and the preview (`Preview · name`) are separate panels
  that stack when space is tight. Previews are syntax highlighted with Chroma and
  paint content matches in the match colour, so they no longer blend into strings
  and comments.
- **Live filename search:** a `Find files by name` section shows the search root
  and the `Type a filename or path…` placeholder above a separate `Results · N`
  list; counts and hidden-file information no longer share a line with the
  keyboard hints.
- **Advanced Search previews scroll:** the mouse wheel (or a swipe) over the
  preview scrolls the file or the matching lines instead of the result list, and
  the preview's border carries a scroll indicator that can be tapped or dragged.
  The result list keeps its own wheel scrolling; selecting another result resets
  the preview to the top.
- **Folder-size analysis:** a compact bordered summary (target, path,
  apparent/allocated size, counts), a `Largest items` table with aligned
  `NAME`/`TYPE`/`SIZE`/`SHARE` columns and proportional bars, a details panel for
  the selection when it fits, and a separate status line for progress, issues and
  sorting.
- **`n` opens a small New file / New folder menu** instead of jumping into the
  folder prompt. `F7` still opens the new-folder prompt directly, and the folder
  flow itself — including cloud remotes — is unchanged. The hint bar, help screen
  and action menu list both entries.

### Fixed
- **Activity log viewer crash.** Selecting the last entry, opening its details and
  pressing `↓` panicked with `index out of range`. The selection is now clamped to
  the visible list at both ends, including an empty log and a filter that matches
  nothing; the details pane reads the clamped selection.
- **Activity log overlay left entries behind.** The log was reloaded before the
  viewer recorded that it had been opened, so the viewer's own entry was missing
  until `r` and its session grouping was off by one.
- Long dialog lists (the format chooser, bookmarks, the editor chooser) now
  scroll with their highlight: the next row appears instead of the highlight
  moving out of the visible box, and the wheel scrolls them too. A slim scroll
  indicator on the dialog's right border shows the position and moves with the
  view; short dialogs draw none. Text dialogs keep their `↑↓ scroll` row.

## [0.9.0]

Advanced Search, reviewable directory comparison, folder-size analysis,
background task tracking, and read-only TAR browsing, alongside safety fixes.

### Added
- **Advanced Search** (`Ctrl+G` from `/`): recursive fuzzy filename and
  content search (`Ctrl+T` switches modes), previews, and read-only inspection
  inside TwinPane. Common source and configuration files receive syntax
  highlighting. Content search skips exact `.git` directories by default,
  while `.gitignore` and `.github` remain searchable; binary files and scan
  limits are reported.
- **Directory comparison** (`D`) for the two local panel folders, with optional
  SHA-256 checks and a copy-only sync plan to review and approve. It never
  generates delete actions.
- **Folder-size analysis** (`A`): cancellable recursive local scans with
  largest-first results and apparent/allocated size totals.
- **Background task view** (`t`) for tracking long-running operations and
  their progress or results. Cancel active tasks and clear completed history.
- **TAR browsing:** browse TAR and supported compressed-TAR archives read-only
  and selectively extract entries.
- Hidden-file visibility now persists across launches.

### Changed
- Archive creation and extraction default beside their source files. Whole
  archives extract into a same-named subfolder, and single-file compression
  preserves the source filename. Archive-creation progress remains visible
  through completion or failure.

### Security
- 7-Zip extraction refuses ambiguous archive listings rather than risk unsafe
  extraction.
- Cloud folder merges refuse symlinked destinations and nested symlink paths.
- Local folder creation validates names before creating them.
- Delete planning marks the plan incomplete if an item disappears during the
  scan, rather than presenting a misleading complete plan.

## [0.8.0]

Cloud remotes, more archive formats and a new-folder key. Two safety
problems in the new code were found and fixed before this release (see
*Security*); no published version had them.

### Added
- Cloud remotes through rclone: `Ctrl+R` opens the Sources picker, and
  either panel can show a configured rclone remote (labelled with its name)
  while the other keeps its folder. Copy and move between local folders and
  remotes, or between remotes, with progress, cancel and the usual conflict
  dialog; new folder, rename and delete on remotes. Loading, empty, offline,
  expired-login and missing-folder states are explained without blocking
  the interface. rclone is optional; TwinPane stores no credentials.
- New folder (`n` / `F7`) in local folders and on remotes.
- Loading spinner: while a folder loads (seconds, for a remote), a spinner
  turns on the panel's path line and the info line says what is loading,
  for how long and that `Esc` cancels. It replaces the static `…`
  and disappears as soon as the folder is listed.
- Extraction (`x`) of TAR, TAR.GZ/TGZ, TAR.BZ2, TAR.XZ, TAR.ZST, TAR.LZ4
  and single GZ, BZ2, XZ, ZST, LZ4 files (built in), and 7Z and RAR with an
  installed 7-Zip, with the same safety rules as ZIP extraction. Unknown and
  password-protected archives are refused with a clear message.
- Installer output: banner, numbered steps, a download progress bar on a
  terminal, colours (off with `NO_COLOR`, forced with `FORCE_COLOR`), a
  check of the required tools, a report of optional companions (rclone, fd,
  7-Zip, editor) and a clear message when interrupted.

### Changed
- Refresh moved from `Ctrl+R` to `Ctrl+L`, because `Ctrl+R` now opens
  Sources. `Ctrl+R` in the bulk-rename dialog is unchanged.
- The menu offers *Sources…* and, on a remote, *Back to local files*.
- `build.sh` and `make build` end by printing the full path of what they
  built (plus, for `./build.sh native`, how to run and install it). The
  README explains where each build command puts its output and how the
  build works.

### Security
- 7Z and RAR extraction leaves symbolic and hard links out before 7-Zip
  runs, by their exact names, so 7-Zip never creates one, not even in
  TwinPane's temporary folder. Files stored "below" a link are skipped with
  it. Before, the result depended on the 7-Zip version: p7zip 16.02 created
  links pointing outside the destination in that folder, and 7-Zip 21 to 23
  refused them and failed the whole extraction (this made CI fail on
  ubuntu-24.04's 7-Zip 23.01). With a 7-Zip older than 21, an archive that
  contains links is now refused before anything is extracted, with a hint
  to install a current 7-Zip.
- Rename on a remote can no longer replace another item. It used to
  allow a new name that differed from an existing one only in letter case,
  so on a case-sensitive remote (Google Drive, S3, SFTP to Linux) renaming
  `a.txt` to `A.txt` while both existed left only one of them. The check
  now uses the folder's listing: an existing name is refused, and so is
  one that differs only in case (the same name on case-insensitive remotes).
  Changing the case of an item's own name still works. File renames are
  also guarded by rclone (`--ignore-existing`), so a file that appears
  during the rename is kept.

### Development
- CI installs rclone (pinned, checksum-checked) so the real-rclone tests
  run. They use rclone's `local` and `alias` remotes on temporary folders,
  never a cloud provider. CI also runs the archive tests a second time with
  the latest 7-Zip release. `TWINPANE_REQUIRE_TOOLS=1` makes the real-tool
  tests fail instead of skipping when rclone or 7-Zip is missing.
- Lint, installer tests and the cross-compile run (and report) even when a
  test fails; the job still fails.

## [0.7.0]

First public release.

### Added
- Help screen (`?`) with a fixed frame: only the content scrolls, the borders,
  title and position stay in place at any terminal size (down to 30×7) and
  on resize.
- Live help filter: `/` in the help screen filters shortcuts by key,
  description or section, ignoring case; `Esc` clears the filter, then
  closes the help.
- Installer script (`scripts/install.sh`) for Termux, Linux and macOS, using
  curl or wget, with SHA-256 verification and atomic installation.
- Release packages for Android ARM64 (Termux), Linux ARM64, Linux x86_64,
  macOS ARM64 and macOS x86_64 (plus a Windows x86_64 zip), with a
  `SHA256SUMS` file, built and published by GitHub Actions from version tags.
- MIT license, logo and wordmark (`assets/`), contributor guide and release
  documentation.

### Changed
- A double tap on a text or Markdown file always asks `Open <file> in
  <editor>?` and waits for Open or Cancel. Before, the save/quit card started
  the editor by itself after 2.5 s, so a double tap could open the editor
  without a decision.
- The save/quit card shown before `e` starts an editor waits for `Enter`.
- The Go module path is now `github.com/ThatOn3Gu7/TwinPane`.

### Known issues
- Termux has no trash: the android build (since 0.3.1) deletes permanently,
  after the red PERMANENTLY confirmation (typing `delete` for folders or
  several items). The documentation said only Windows lacked a trash.

## [0.6.0]

### Added
- Compression into ZIP, 7Z (needs an installed 7-Zip), TAR, TAR.GZ, TAR.XZ,
  TAR.ZST, TAR.BZ2, TAR.LZ4 and single-file GZIP, XZ, ZSTD, BZIP2 and LZ4
  (`z`).
- Bookmarks (`B` add, `b` list).
- Open in the default app and Open with (`o`, `O`), using `termux-open` in
  Termux and `xdg-open`/`open` on desktops; Share in Termux.
- Action menu (`M`, or a tap on the TwinPane title).
- Storage overview of the panel's filesystem (`i`).

## [0.5.0]

### Added
- Properties dialog (`P`): details, rename, permission editing.
- ZIP archives: browse without extracting, view entries, extract safely,
  create ZIP files.
- Read-only viewer (`v`/`F3`, `Enter` on a file) with wrapping, line numbers
  and search.
- Padded hint-bar chips.

## [0.4.0]

### Added
- Scroll indicators, a context-aware hint bar, tap and swipe support through
  the terminal's mouse reporting, and a card with the editor's save/quit keys.

### Changed
- One hidden-files switch for both panels (`h`, `H` or `.`).

## [0.3.1]

### Fixed
- `e` crashed TwinPane on Termux with `SIGSYS: bad system call`. Termux now
  has its own `android-arm64` build, and no build uses system calls that
  Android forbids.

### Added
- Editor chooser (`E`), live filename search box (`/`), gray selection that
  is shared when both panels show the same folder.

## [0.3.0]

### Added
- Sorting by name, size, time and type (`s`, `S`), recursive filename
  search, bulk rename.

### Fixed
- The terminal hand-over to the editor (job control, terminal reset, key
  bursts).

## [0.2.0] and earlier

### Added
- Dual-pane navigation (phase 1).
- Copy, move, rename and delete (trash first), external editing (phase 2).

[0.9.0]: https://github.com/ThatOn3Gu7/TwinPane/releases/tag/v0.9.0
[0.8.0]: https://github.com/ThatOn3Gu7/TwinPane/releases/tag/v0.8.0
[0.7.0]: https://github.com/ThatOn3Gu7/TwinPane/releases/tag/v0.7.0
