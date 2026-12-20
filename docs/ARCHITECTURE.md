# TwinPane architecture

Go module `github.com/ThatOn3Gu7/TwinPane` (Go 1.23, no cgo). The program is
`cmd/twinpane`; everything else is in `internal/`.

## Layers

```
cmd/twinpane ──► internal/ui ──► internal/panel ──► internal/fsys
                   │  │  │              │
                   │  │  └──► internal/theme ◄┘
                   │  └─────► internal/ops      (phase 2, no UI imports)
                   ├────────► internal/editor ─┐ (phase 2/3, no UI imports)
                   ├────────► internal/search ─┴► internal/proc (v0.3.1)
                   ├────────► internal/cloud  ──► internal/proc (phase 9, rclone)
                   └────────► internal/foldersize ──► internal/storage (local folder scans)
```

| Package | Responsibility | Knows about |
|---|---|---|
| `fsys` | Reading directories, `Entry`/`Listing` types, sorting, size/time formatting, name sanitising. Defines the `Lister` interface. | stdlib only |
| `panel` | One panel's state (path, entries, cursor, scroll offset, selection, error, loading). Has navigation methods, async loads that return `tea.Cmd`, and rendering at a given size. | `fsys`, `theme`, Bubble Tea types |
| `fileext` | File-extension catalogue for New file: 238 extensions in 15 categories, category/name/description search, and the naming rules (`SplitExtension`, `FinalName`, `NormalizeExtension`). No I/O and no UI imports. | stdlib only |
| `theme` | Every Lip Gloss style in one struct. | Lip Gloss |
| `ops` | File-operation engine: `Validate`, `Run` (copy/move), `PlanDelete`/`Delete`, the `Trasher` interface with the managed `TrashStore` (and `NoTrash`), `ValidateName`/`Rename`. Reports through plain callback hooks. | stdlib, `x/sys` |
| `editor` | Picks the external editor (`$VISUAL` → `$EDITOR` → fallbacks), checks whether a file is editable or binary, builds the `*exec.Cmd`. Phase 3: `Process` runs it with terminal hand-over and job control (`process_jobctl.go`, termios per OS). | stdlib, `x/sys` |
| `search` | Live filename indexing (`Index`, `Filter`, `Rank`), cancellable content traversal (`RunContent`, bounded by file/byte/result limits and skipping exact `.git` directories), and FZF-inspired fuzzy subsequence ranking (`FuzzyRankContext`). | stdlib, `proc`, `textview` |
| `proc` | v0.3.1: `LookPath` and `Start`/`Wait`/`Kill` without the system calls Android's seccomp filter forbids. All program lookups and starts go through it. | stdlib, `x/sys` |
| `cloud` | Phase 9: rclone remotes. `Detect`, `Client.Remotes`/`List`/`Stat`/`Mkdir`/`Rename`/`Delete`/`Transfer`, the `Path` type (`remote:path` or local), and `Error` with an `ErrKind` that explains failures (not installed, login, network, missing, exists, unsupported, locked config, cancelled). Starts rclone through `proc`, never a shell. | stdlib, `proc`, `ops` (transfer types) |
| `foldersize` | On-demand local recursive scan: apparent and allocated totals, bounded largest-entry samples, mount/volume boundaries, identity-based duplicate avoidance, cancellation and batched progress. Does not import UI or modify files. | stdlib, `storage`, platform syscalls (`x/sys/unix` on Unix) |
| `settings` | `settings.json`: one versioned record of every durable preference (startup folders, sort, notifications, theme, editor, mouse, viewer, compression, history retention, activity log). `Save` refuses to overwrite a damaged or newer file; `Normalized` forces out-of-range values back to defaults. | stdlib, `bookmarks` (config dir) |
| `keybinding` | `keybinding.json`: the registry of every action (name, section, default keys, help text and compact label), the key parser that turns `ctrl+l`/`alt+left` into canonical `tea.KeyMsg` strings, and the loader that merges overrides, warns about unknown names, unusable keys and duplicates inside one section, and never overwrites a damaged or newer file. `Set` answers `Matches`/`Primary`/`Label` for the interface. | stdlib, `bookmarks` (config dir) |
| `history` | Operation history (`history.json`): one session per launch, newest-first operations, statuses including `interrupted`, retention pruning that never drops the running session, atomic replacement and `corrupt-<timestamp>` recovery. Read-only helpers feed the Tasks screen. | stdlib, `bookmarks` (config dir) |
| `activity` | The activity log: an append-only NDJSON store (`Log`), the redactor, the rotation/age policy, entry decoding with malformed-line recovery, and the category/level/query filters the viewer reuses. | stdlib, `bookmarks` (config dir) |
| `pkgs` | Package management with the system's own programs: detection from `os-release`/`$PATH`/Termux, a plan of `Command{Argv, NeedsRoot, Why}` per manager (apt/dpkg, pacman, dnf/rpm, apk, Termux `pkg`, `msiexec`), file-format dispatch (AppImage is copied, not installed), per-manager installed lists, and a runner that executes the planned commands in their own process group and records the transcript. No UI imports. | stdlib, `fsys`, `ops`, `proc` |
| `dircompare` | Directory comparison: the two-folder scan, entry kinds, optional SHA-256 verification of matching files, and the copy-only sync plan (never a deletion). No UI imports. | stdlib, `fsys` |
| `ui` | Root `tea.Model`: owns two panels, routes keys to the active one, lays out the screen, and renders the title, status line, footer and help. Phase 2 adds dialogs (`dialog.go`, `input.go`), operation sessions (`fileops.go`) and editor launching (`edit.go`). | everything above |

A panel never refers to the other panel. Cross-panel actions such as `=` (and
copy/move later) live in `ui`.

## Async loading

`Panel.Load(path, focus, mode)` increments a per-panel sequence number and
returns a `tea.Cmd`. The command reads the directory off the UI goroutine and
returns `panel.LoadedMsg`. `ui` routes the message to `Panel.Apply`, which
ignores any result whose sequence is not the latest. Load modes:

- `LoadNavigate`: on error, keep the current directory and return the error
  (shown in the status line).
- `LoadForce`: on error, switch to the path anyway and show the error inside
  the panel (used for the initial home directory).
- `LoadRefresh`: keep the cursor and selection by name. If the directory has
  vanished, climb to the nearest existing ancestor.

## On-demand folder-size analysis (`internal/foldersize`, `internal/ui/foldersize.go`)

`foldersize.Scan(ctx, root, options, report)` is independent of Bubble Tea. It
uses `Lstat`, opens only verified directories with no-follow/directory-only
flags on Unix and reparse-point-aware handles on Windows, reads entries in
batches of 128, and checks cancellation between batches and entries. Leaf
special files are never opened. The scanner revalidates directory identity
before traversal and tracks `(device, inode)` identities on Unix; Windows
uses normalized path identity plus volume-path checks. Other supported builds
fail closed where a same-filesystem identity cannot be established.

A `Node` stores recursive totals/counts and children for directories. Direct
file/link/special rows are bounded to the 20 largest apparent-size and, where
available, allocated-size entries per directory, with a 20,000-slot global
cache. Stored directory results are bounded to 100,000 nodes and depth 128; reaching
that cap stops traversal with a partial result. All byte sums use saturating
`uint64` addition; overflow is visible as a lower bound and also makes the
result partial.
`FormatBytes(uint64)` lives in this package so these values never pass through
`fsys.HumanSize(int64)`. Unix allocation is reported as `st_blocks × 512`;
other targets may report it as unavailable. Hard-linked paths intentionally
count once per pathname. Symlinks contribute their own `Lstat` length and are
never followed; directory metadata and special-file sizes are excluded.

Mount/volume policy is fail-closed: Linux/Android require a parsed mount
table and compare mount points; if it is unavailable or a path is unmatched,
the child is skipped. Other Unix targets compare device IDs, which cannot
distinguish every same-device bind mount; Windows compares volume paths. A
detected different filesystem, or an unverifiable boundary, is skipped and
makes the result partial. Directory-identity duplicates are skipped and
disclosed; because that directory identity was already scanned, its
unique-tree data is not counted twice. Unreadable/disappearing paths,
depth/directory limits, and read/close errors make totals partial lower
bounds. Root failures are failed; context cancellation is distinct; complete
means there were no scan errors, excluded filesystem boundaries, or arithmetic
overflow. Results are not atomic filesystem snapshots.

The UI keeps a scan worker off the model loop. Its callback coalesces progress
into a one-slot channel; one `tea.Cmd` waits for the next event and rearms
itself, so the scan cannot flood Bubble Tea. The `A` shortcut picks one marked
real directory, otherwise a real cursor directory, otherwise the active
folder; archives, remotes and busy file operations are refused. The overlay
owns navigation/sort state only—it never calls panel navigation or selection
methods. Escape cancels, and a second Escape can dismiss the view while a
filesystem call winds down. Refresh rescans the original root and restores the
current relative directory where possible.

## File operations (phase 2)

### Engine (`internal/ops`)

`ops` has no Bubble Tea dependency and is tested on real temp directories.

- `Validate(Request)` rejects relative, missing or root sources, a missing
  destination, copying into the same folder, and copying a folder into itself
  or a descendant. The descendant check resolves symlinks and compares with
  `os.SameFile`, walking up from the destination.
- `Run(ctx, Request, Hooks) Result` scans first (totals for progress and a
  free-space check), then transfers each top-level item:
  - **Files** are copied to `.twinpane-*.tmp` in the destination folder, then
    the size is checked. For moves they are also `fsync`ed and SHA-256 verified.
    Only then are they renamed into place: `RENAME_NOREPLACE` when not
    overwriting, a plain rename when overwriting. Any failure removes the temp
    file, so destinations are never truncated or half-replaced.
  - **Folders** are created (or merged into after a Merge decision). Their
    mode and mtime are applied after the children.
  - **Symlinks** are recreated, never followed.
  - **Moves** try `rename(2)` first. On `EXDEV` they copy and verify each file,
    then remove its source. A source folder is removed (with `os.Remove`, never
    `RemoveAll`) only if every child completed. Removal failures after a
    verified copy go to `Result.Leftovers`.
  - **Conflicts** call `Hooks.Conflict`. A nil hook means Skip.
    `Decision.ApplyAll` turns the answer into a policy for the rest of the
    run. Type mismatches (file vs folder) are errors and are never replaced.
  - **`ENOSPC`/`EDQUOT`** set `Result.Fatal` and stop. Context cancellation
    sets `Canceled` (not counted as an error). Every other failure is a
    per-item `ItemError`, and the run continues.
- `PlanDelete` validates with `CheckDeletable` (absolute, not root, not
  `.`/`..`, not `$HOME` or any ancestor of it, must exist). It counts files,
  folders and bytes, flags `Recursive` and `Incomplete`, and asks the
  `Trasher` whether every path can be trashed. `Delete` re-checks each path,
  then either trashes it or removes it post-order with `Lstat`, so links are
  never followed. A folder is kept if anything inside it failed.
- `TrashStore` is the trash every platform uses — the application's own store
  rather than the desktop's, because Termux has no trash and Windows' Recycle
  Bin needs COM. The layout is `data/<id>` (the item, moved with
  `rename(2)`) and `info/<id>.json` (`name`, `origin`, `deletedAt`, `bytes`,
  `dir`); the id is a UTC timestamp plus a counter, so equal names never
  collide and `Restore` can never overwrite. `OpenTrash(dir)` creates both
  folders with mode 0700; `DefaultTrashDir()` picks
  `$XDG_DATA_HOME/twinpane/trash` (else `~/.local/share/twinpane/trash`) or
  `%LOCALAPPDATA%\TwinPane\trash`. `Available` requires the *same device*
  as the trash and refuses anything already inside it; `Put` writes the index
  record first and removes it if the rename fails, so a failed attempt leaves
  no trace. `Restore` renames back to an absolute destination and only falls
  back to a copy (then delete) across filesystems.
- **Ids and removal order.** Ids come from an atomic counter, and `Put` retries
  with a fresh id when the index write or the rename finds the name taken
  (another TwinPane sharing the trash, a clock that stepped back), so a clash
  is not a failed delete. `Remove` claims the record by renaming it to
  `<id>.json.removing` and only then deletes `data/<id>`: a crash in the middle
  leaves a claim, which `repair` finishes on the next sweep, instead of data
  no record points at.
- **Eligibility** is decided on the item itself: `checkTrashTarget` refuses
  anything inside the trash, the trash itself, and any folder that *contains*
  the trash (the move would have to put it inside itself), and compares the
  item's own device with the trash's rather than its parent's.
- `Sweep(keepDays, capBytes)` is the retention: it drops entries older than
  `keepDays` (default 29, bounds 1–365) and then the oldest items while the
  trash is over the cap. `CapBytes()` is a tenth of the free space of the
  trash's filesystem (1 GiB when unknown; `TWINPANE_TRASH_CAP` overrides).
  `Empty` and `Remove` claim the index file first, so two windows sharing one
  trash cannot remove the same item twice. `NoTrash` (a reason string) stands
  in when no location can be resolved, and the delete plan then reports the
  reason and asks for a permanent delete.
- Test seams (package variables): `moveRename` (forces `EXDEV`), `wrapWriter`
  (injects write errors or corruption), `freeSpaceFn`, `sameDeviceFn`,
  `homeDirFn`.

### UI integration (`internal/ui`)

- **Dialogs** (`dialog.go`) are modal. While `App.dialog` is set it gets every
  key. A dialog has body lines (text, left-truncated paths, warnings), buttons
  with hotkeys and a focused default, an optional `lineInput` with `onSubmit`,
  an optional checkbox (apply to all), and scrolling. It is drawn centred over
  a dimmed plain-text copy of the screen. `x/ansi` v0.4 has no left-cut, so
  the backdrop is stripped of colour and cut by cell width.
- **Safety of key input:** text fields receive the raw `KeyMsg`, including
  paste. Button dialogs ignore paste. When several runes arrive in one
  message, the remaining runes are discarded as soon as one of them opens a
  dialog, so "dy" can't confirm a delete.
- **Sessions** (`fileops.go`): `startTransfer`/`startDelete` run the engine
  in a goroutine. Hooks send messages on a buffered channel:
  - progress messages are dropped if the UI is behind;
  - conflict and low-space messages carry a reply channel, and the engine
    waits on it or on `ctx.Done()`;
  - a final done message.

  A `listen` command reads one message at a time. A
  `tea.Tick(progressDelay)` reveals the progress box, so quick operations
  don't flicker. While a session or delete scan runs, only `Esc`/`Ctrl+C`
  (cancel) are accepted.
- **Completion** refreshes both panels with sensible focus (the next entry
  after deleted or moved items, and the moved or copied item in the
  destination). It shows a coloured status summary built from the engine's
  real counts, and a scrollable report dialog for errors, leftovers and
  fatal stops. Selections are cleared only after full success.
- **Edit** (`edit.go`): `editor.Check` and `editor.Resolve`, then a binary
  warning dialog if needed, then `ExecFunc` (default `tea.ExecProcess`). The
  resulting `editorDoneMsg` refreshes both panels.
- Injection for tests: `Options.Trasher`, `Options.EditorEnv`, `Options.Exec`.

## Phase 3

### Editor hand-over (`internal/editor/process*.go`, `internal/ui/edit.go`)

**Root cause of the v0.2.0 corruption.** `exec.Cmd` started the editor in
TwinPane's process group. Neovim's suspend (`Ctrl+Z`, `:suspend`) calls
`kill(0, SIGTSTP)`, which stops the whole group, so TwinPane was stopped too
and the shell regained the terminal. Two more problems made things worse:
- The input coalescing ("burst splitter") executed every rune of a burst as a
  command, so `e:wq` reached TwinPane, and `ee` started the editor twice.
- An editor killed by a signal left its terminal modes enabled.

**Process.Run (POSIX):**
1. `SaveTerminal` (termios snapshot).
2. Start the editor with `SysProcAttr{Setpgid: true, Foreground: true, Ctty}`,
   so it gets its own process group and owns the terminal. TwinPane ignores
   `SIGTTOU`/`SIGTTIN` around the hand-over.
3. Wait with `WUNTRACED`. If the editor stops itself (`SIGTSTP`), TwinPane is
   not affected. It takes the foreground back, restores termios, gives the
   foreground to the editor again and sends `SIGCONT`, so the editor redraws
   and continues. The result records that this happened.
4. Afterwards: take the foreground back, restore termios, write
   `ResetSequence` (mouse, focus, bracketed paste, kitty keyboard,
   modifyOtherKeys, keypad, cursor shape), and `tcflush(TCIFLUSH)` keys and
   terminal replies addressed to the editor.

`ui/edit.go` wraps this in `tea.Exec`, which releases Bubble Tea's terminal
(alt screen, raw mode, input reader) before and restores it after. While
`a.editing` is set and for a short quiet period afterwards, keys are ignored.
`ExitError`/`DescribeExit` turn the outcome into status text (start failure,
exit code, signal, suspended-and-resumed).

Windows uses console-mode save/restore and flushes console input through a
lazily loaded `FlushConsoleInputBuffer`. There is no job control there.
`cmd/twinpane/main.go` saves the terminal at start, and if `prog.Run()`
returns an error it calls `editor.RescueTerminal` and restores the settings.

**Burst rule (`ui/app.go`).** When a `KeyRunes` message holds several runes,
the first is a command. Later runes run only if they are movement keys
(`j`/`k`, …) **and** `uiState()` (dialog, overlays, busy, editing, help) is
unchanged. Typeahead, pastes and late terminal replies can therefore never
trigger a second command or answer a dialog.

### Search (`internal/search`, `internal/ui/search.go`)

`search.Run` walks with `os.ReadDir`, never follows symlinks, honours the
panel's hidden setting, counts unreadable directories, stops at `MaxResults`
(10 000), and sends cumulative counters plus new results every `Interval`.
The UI runs it in a goroutine with a `context.CancelFunc` and a `recover`
that turns a panic into a final error update. It listens with a `tea.Cmd`
that re-arms itself per update. The overlay (`searchView`) replaces the panel
body. `Enter` loads the result's directory with `RefreshFocus(name)`, and `Esc`
cancels the context. Stale updates from a previous search are dropped by
search id.

Advanced Search is a separate `advancedSearchView`, reached with `Ctrl+G`
from the existing `/` box. It keeps the query and panel index but never calls
`Panel.Load` or mutates either panel. The file index streams once in the
background; query ranking runs on cancellable snapshots through
`FuzzyRankContext`. Content mode runs `RunContent` per query, checks context
between paths, opens only regular files (no-follow/nonblocking flags on Unix),
uses `textview`'s binary classifier, and bounds each scan to 500,000 paths,
200,000 regular files, 1 MiB per file, 10,000 matching files, and 512 MiB in
total by default. Only directories whose basename is exactly `.git` are
pruned; hidden lookalikes remain searchable. Each content update carries only
its new matches; the UI ignores stale generations after query changes and uses
a separate 256 KiB preview worker for the selected filename result. Enter overlays the normal viewer in
read-only inspection mode; closing it exposes the same search state.

### Sorting (`fsys.SortEntries`, `panel`)

`fsys.Options{ShowHidden, Sort, Desc}` per panel. `SortEntries` keeps
`..` → directories → others, sorts within groups, and puts unavailable
metadata last in either direction. Ties go by name. `panel.CycleSort` /
`ReverseSort` / `ToggleHidden` reload with the current entry as focus.
The summary shows `SortLabel` (`name ↑`).

### Targets and bulk rename

`panel.Targets()` is the single rule: the selection, otherwise the cursor
entry (never `..`). It is used by copy, move, delete, rename and edit.
`ui/bulkrename.go`'s `beginRename` routes: 0 targets → status, 1 →
`renameOne`, more → bulk overlay.

`ops.PlanBatchRename(dir, items)` validates every new name (`ValidateName`,
duplicates under the directory's case folding, which is probed with
`caseInsensitiveDir`, and existing names outside the batch or kept by the
batch) and marks each item. `ops.ApplyBatchRename` orders the jobs:
- A rename runs once its target name is free.
- Cycles are broken through a temporary name (`.twinpane-rename-<pid>-<n>`),
  and case-only changes on case-insensitive filesystems go through one too.
- Every step uses the no-replace rename (`rename_linux.go` `RENAME_NOREPLACE`,
  `rename_darwin.go` `renamex_np(RENAME_EXCL)`, `rename_windows.go`
  `MoveFileEx` without `REPLACE_EXISTING`, `rename_other.go` check + rename).

If a step fails, dependents are reported as blocked, temporary names are
restored where possible, and anything left under a temporary name is
reported as stranded. `nametransform.go` implements find/replace (plain or
RE2), patterns (`{name}` `{ext}` `{n}` `{n:3}`) and case changes. The overlay
never touches the disk until `a` → confirmation → `y`.

## v0.3.1 (feedback round)

### Termux crash (`internal/proc`)

**Root cause.** The user's dump on `e` was `SIGSYS: bad system call` with
`r8 = 0x1b7` (syscall 439, `faccessat2`) under Termux. Android's zygote installs
a seccomp filter (bionic `SYSCALLS.TXT` / `SECCOMP_*.TXT`) that traps calls
outside its allowlist, and Go cannot catch that `SIGSYS`. In a `GOOS=linux`
build, `os/exec.LookPath` uses `faccessat2`, never allowed on Android, and
`os.StartProcess` probes `pidfd_open` (Android 11+ only) and can use
`clone3` (never). So TwinPane died while *looking up* the editor, before
anything from phase 3 ran. Phase 3's process-group diagnosis fixed real
bugs, but not this crash.

**Fix, in two layers:**
1. `build.sh` adds `android/arm64` (`GOOS=android`, `CGO_ENABLED=0`): the
   runtime and `x/sys` then use Android-safe paths. `main.go` shows a
   notice if a linux build detects Android (`ANDROID_ROOT`,
   `TERMUX_VERSION`, `/system/bin/linker64`).
2. TwinPane's own code avoids the calls in every build:
   - `proc.LookPath` scans `$PATH` and checks with `syscall.Access` →
     `faccessat` (48).
   - `proc.Start` uses `syscall.ForkExec`, which uses neither pidfd nor
     clone3.
   - `Child.Wait` uses `wait4`. On Linux/Android it first blocks with
     `waitid(WEXITED|WNOWAIT)` and then reaps under the mutex that `Kill`
     takes, so a cancel can never signal a recycled pid (the same scheme as
     `os.Process`). On other Unixes `wait4` runs unlocked, so a cancel never
     blocks behind a running tool.
   - `guard_test.go` fails the build's tests if `exec.LookPath`,
     `exec.Command`, `os.StartProcess`, `tea.ExecProcess` … appear in
     non-Windows code.

**Verification without a device:** `scripts/android_seccomp.py` runs a
program under a seccomp filter that traps `faccessat2`, `openat2`,
`close_range`, `fchmodat2`, `clone3` and (profile android8) `pidfd_*`. The
trap fires only for calls from the static Go binary (instruction pointer
below `0x10000000`), so glibc tools such as bash and nvim keep working.
`scripts/android_check.sh` drives the TUI under it. v0.3.0 dies with the
user's dump (`SIGSYS … 0x1b7`), and v0.3.1 passes edit, chooser, multi-file,
`Ctrl+Z` and search with fd and find.

### Editors (`editor.Resolve`, `editor.Detect`, `ui/edit.go`)
- `Resolve`: `$VISUAL` → `$EDITOR` → the first entry of `Detect`. An unusable
  variable gives a `Note` ("… from $EDITOR was not found, used nvim") instead
  of an error.
- `Detect` lists `$VISUAL`/`$EDITOR` and the `KnownEditors` found in `$PATH`
  (GUI editors only with `DISPLAY`/`WAYLAND_DISPLAY`, never on Android). It
  drops duplicates that resolve to the same file (vi → vim symlinks).
- `editPaths(paths, choose)`: `CheckFiles` → (chooser dialog | `Resolve`) →
  binary confirmation → `runEditor`. The chooser is a list dialog
  (`dialog.go` list mode). It adds "tabs" (`-p`) / "side by side" (`-O`)
  rows for vim-likes with more than one file, and disables `Single` editors.
- `process_jobctl.go` starts the editor through `proc.Start` with the same
  foreground-group hand-over as phase 3. When stdout and stderr are the same
  writer, they share one pipe (no data race, like `os/exec`).

### Selection (`panel.selection`, `App.syncSelections`)
- A panel's selection is a `*selection` (name set + reference count).
  `App.Update` wraps `update` and then calls `syncSelections`: if both panels
  show the same path, `ShareSelection` merges them into one set (so changes
  show in both at once). Otherwise the right panel `Unshare`s. A panel that
  changes directory `detach`es to a new empty set.
- `Selection()` and `Targets()` only return entries the panel lists. A
  refresh keeps dot-file names it hides while the set is shared, because the
  other panel may show them.
- Rendering: `theme.Selected` is a 240 background. The ✓ column and yellow
  foreground are gone. On the cursor row the cursor bar wins; the summary
  ("N selected") still counts that item.

### Live search box (`ui/search.go`)
- `/` creates a `searchView` and starts `search.Index` in a goroutine
  (context cancel, `recover`). `DetectBackends` order: `fd`/`fdfind`
  (`--print0 --color never --no-ignore --show-errors [--hidden]`), `find`
  (`-mindepth 1 … -print0`, dot-entries pruned unless hidden), built-in walker.
  If a tool fails before producing anything, the next backend is tried and a
  note is recorded. Tool stderr lines count as unreadable folders.
- Cancel (`Esc`, `q`, closing) cancels the context, and a goroutine
  `Kill`s the tool.
- Updates arrive in batches. New entries are filtered incrementally and
  appended (`Filter(from)`), so the list doesn't jump. A query change runs
  `Filter` + `Rank` over the whole index (exact < prefix < contains, then
  depth, then path). The final update re-sorts and re-ranks, keeping the
  cursor on its item.
- Keys go dialog → search box → bulk overlay → panels. The box has two focus
  modes (text field / result list), and marks are a path set. `searchEdit`
  calls `editPaths`, and the box stays open afterwards. `searchJump` loads the
  folder with `RefreshFocus`.

### Advanced Search (`ui/advanced_search*.go`)
- `Ctrl+G` in the live `/` view copies its root, panel index, hidden-file
  preference, and query, then cancels the quick-search index. `/` itself is
  unchanged. The overlay doesn't load or navigate either panel.
- Filename mode ranks streamed `search.Entry` snapshots off-loop. Query
  generations and contexts discard stale work; index batches arriving during
  ranking mark the result dirty so the newest snapshot is ranked next.
- `Ctrl+T` preserves the same input while switching to cancellable content
  traversal. Exact `.git` components are pruned; `.github`, `.gitignore`, and
  other hidden paths remain in scope. Binary/unreadable files and partial
  files are counted; match excerpts are limited per file.
- Filename previews are loaded in a separate bounded worker. Content previews
  use the stored matching-line excerpts. Enter opens `viewer` with the search
  term and matching line; the viewer's Escape closes only the viewer, leaving
  the query, results, cursor, and both panels untouched.
- Wide terminals place results and preview side by side; narrow terminals
  stack them and compact further at short heights. Footer hints and contextual
  help show the active mode and keys.

## Phase 4 (v0.4.0): usability, touch, polish

### Scroll indicators (`internal/scrollbar`, `panel/view.go`, `ui/search.go`, `ui/bulkrename.go`)
- `scrollbar.Thumb(total, visible, offset, track)` returns the thumb's start
  and length. The length is proportional to visible/total, at least 1 cell,
  and the thumb touches the track's end exactly when the last row is visible.
  It returns nothing when everything fits. `scrollbar.OffsetAt` is the
  inverse, for clicks and drags on the track. `scrollbar.Cells` returns a
  per-row on/off slice for renderers.
- Panels draw the thumb (`panel.ScrollThumbChar`, `┃`) on their own right
  border, in the list rows only, so no name column is used. The search box and
  the bulk overlay draw it in the padding column next to the border. Every
  frame derives it from the list state (entries, offset, rows), so sort,
  hidden toggle, refresh, resize and new search results need no extra
  updates.
- `Panel.TrackCell`/`HitTest` expose the geometry to the mouse code. Panel
  has no public width or list-top values; hit-testing stays inside the
  package that renders.

### Hint bar (`ui/hints.go`)
- `hints()` (with `browseHints`, `searchHints`, `bulkHints`, `dialogHints`)
  returns `barItem{key, desc, send}` for the current screen,
  routed in the same order as keys: operation running → help → dialog →
  search box → bulk overlay → panel error → browse. Dialog hints are built
  from the dialog's buttons/list/input, so they can't disagree with them.
  Browse hints depend on the cursor and targets (no c/m/r/d on `..`,
  "bulk rename" with several targets, e/E only for files).
- `footerView` fits items into the width. Items are listed most important
  first. Below 80 columns a compact style without padding is used. Items that
  still don't fit are dropped from the end, and the pinned `? help` always
  stays, right-aligned. It
  records `footerHits` (x ranges plus the key to send) for taps. An empty
  list renders an empty line.

### Mouse and touch (`ui/mouse.go`, `cmd/twinpane/main.go`)
- `tea.WithMouseCellMotion()` (DECSET 1002 + SGR 1006) unless `--no-mouse` /
  `TWINPANE_NO_MOUSE`. Termux supports both. From termux-app's
  `TerminalView`/`GestureAndScaleRecognizer`: a finger tap sends press +
  release at once at the tapped cell, a swipe sends one wheel event per row
  at the start cell, and long press, pinch and finger drag are kept by
  Termux.
- `handleMouse` routes like keys: hint bar row → dialog → (busy: ignore) →
  help → search box → bulk overlay → panels. It ignores everything while
  `keyBlocked()` (editor running, quiet period after it) or while quitting.
- Taps: press on a row = focus panel + `SetCursor`. `doubleTap(area, index)`
  with a 450 ms window opens (`openEntry`: directory → `Open`, file →
  `editPaths`), then resets, so a triple tap is one open. Buttons, list items
  and hint-bar items act on release only if the press hit the same target,
  and not within `dialogGuard` (400 ms) of the dialog opening (`dialogAt`).
  The time comes from `a.now` (injectable clock in tests).
- `renderDialog` records `dialogHit`s (buttons, list items, toggles) in
  screen coordinates via `overlayOrigin`. `boxY0/boxY1` tell whether the
  box covers the hint bar row.
- Wheel: `Panel.ScrollBy` moves the viewport of the panel under the pointer,
  pulling the cursor along to keep it visible; focus doesn't change. The
  search and bulk lists have equivalents. Mouse drag on the track
  (`dragState`) uses `OffsetAt`.
- After the editor exits, the mouse mode is re-enabled explicitly (the
  editor may have reset it): the `editorDoneMsg` handler returns
  `tea.EnableMouseCellMotion`.

### Hidden files (`App.showHidden`, `panel.SetShowHidden`)
- One flag on the App. `h`/`H`/`.` flip it and call `SetShowHidden` on both
  panels. That reloads and keeps the cursor entry and its screen row (row-keep
  logic in `panel.go`), falling back to the nearest visible neighbour, and
  deselects entries that became hidden. Both panels always get the same
  value, and the search box reads it from its panel's options, so the box
  and the panels can't disagree.

### Bulk rename guidance (`ui/bulkrename.go`)
- `bulkCommitLine(w)` is one always-visible line in the overlay, derived from
  the plan (`Invalid`, `Changes`). It names exactly the keys `bulkKey` and
  the confirmation implement (`a` → dialog → `y`/`Rename (y)`; `Esc`
  cancels). `firstFit` picks the longest variant that fits.

### Editor save/quit card (`editor/hint.go`, `ui/edit.go`)
- `Editor.Hint()` maps the resolved executable (symlinks followed, `.exe`,
  `vim.basic`-style suffixes and Windows paths stripped) to a `SaveHint`
  (Name, Known, Short, Save). Neovim, Vim, vi, Helix and Kakoune share the
  `:w`/`:q` text under their own names; nano, micro, Emacs, Joe and mcedit
  have their own; GUI editors get "Ctrl+S, then close". Anything else gets
  generic text that names the editor.
- `runEditor` shows `dlgEditTip` (unless `--no-editor-tips`) for the first
  launch per editor (`tipsShown[tipKey]`). Up to v0.6.0 an `editTipMsg` tick
  (2.5 s) started the editor if the card was still showing. Since v0.7.0 the
  card waits for Enter / Open; Esc cancels (see Phase 7). The editor itself is started exactly as before;
  the card is the only place the keys can be shown, because the editor owns
  the terminal.
- `fileStamp` (size + mtime) before/after gives `saved` / `nothing saved
  (unchanged). To save in <editor>: <Save>`. "Nothing saved" re-arms the card.
  Notes such as "$EDITOR was not found" come before the save hint in the
  status, so truncation cuts the hint, not the warning.

## Phase 5 (v0.5.0): properties, archives, viewer

### Hint chips (`theme.FooterKey`, `ui/hints.go`)
- `theme.FooterKeyPad = 2`. The chip style carries `Padding(0, FooterKeyPad)`,
  so Lip Gloss draws the padding with the chip's background: no literal
  spaces and no raw ANSI. `hintSegment` = chip + `FooterDesc.Render(" desc ")`.
  `fitSegment` shortens only the first description on very narrow screens.
  `footerHits` cover chip plus description, so taps on the padding count.

### Properties (`internal/fileinfo`, `ui/props.go`)
- `fileinfo.Stat` (Lstat-based) returns type, size, mtime, uid/gid plus names,
  link target and target type, the direct item count of folders (one
  `ReadDir`, never recursive) and `ChmodOK`/`ChmodWhy`.
- `chmodSupport` refuses chmod for:
  - symbolic links;
  - items owned by another user (unless euid is 0);
  - filesystems found by `statfs` magic that can't store Unix permissions:
    FUSE 0x65735546, sdcardfs 0x5DCA2DF5, esdfs 0x00050001, FAT 0x4d44 and
    exFAT 0x2011BAB0;
  - read-only mounts (`ST_RDONLY`).
- The owner-based refusal (other users, root exception) is in
  `owner_unix.go`. The statfs and read-only checks (`fs_linux.go`) are
  Linux/Android only. Other Unix systems rely on the verification in `Chmod`.
- `fileinfo.Chmod` uses `os.Chmod` (fchmodat, allowed by Android's seccomp
  policy; fchmodat2 is not) and then re-reads the mode: a silently ignored
  change returns `ErrIgnored`. On Android, user names come from a table
  (`androidName`: `u<user>_a<app>` and a few system IDs), because
  `os/user` has no data there.
- `ui.propsView` is an overlay like the dialogs (`a.props`) with its own focus
  model: name field, nine permission cells, Apply, Close. Rename uses
  `ops.Rename` (never replaces, validates); permissions use `fileinfo.Chmod`.
  After Apply the dialog re-stats and refreshes both panels (focus follows
  the renamed item). Hit regions are recorded at render time. Clicks act on
  release over the same target, after `dialogGuard`. Archive entries get a
  read-only variant.

### Archives (`internal/archive`, `panel` archive mode, `ui/archive.go`)
- `archive.Open` reads the central directory (`archive/zip`) and builds a
  virtual tree: `entries` by inner path and `children` per folder. Implicit
  folders are added; names are normalised by `cleanName`, which rejects
  absolute paths, drive letters, `..` and NUL. Rejected names go to
  `Unsafe`. Duplicates and encrypted entries are counted.

**Locked archives (`zipcrypto.go`).** A ZIP entry with the encryption flag
is decrypted by TwinPane itself: the traditional PKWARE "ZipCrypto" stream
cipher (APPNOTE 6.x), whose three keys are seeded from the password and fed
every plaintext byte. The 12-byte header in front of the data is decrypted
first and its last byte checked against the entry's CRC-32 or MS-DOS time —
that is what tells a right password from a wrong one, and it is all that is
read by the password gate. `Extract` runs that gate before `prepareDest`
when the caller set `RequirePassword`, so a missing or wrong password fails
with `ErrEncrypted` / `ErrPassword` before the destination folder exists and
the UI can prompt and run the same request again; without the flag the
locked entries are simply reported and the open ones extracted, as before.
WinZip AES (method 99) is not implemented and is handed to 7-Zip by
`ExtractAny`, like 7Z and RAR; the password reaches 7-Zip as `-p…` on its
command line (TwinPane's own log redacts it — see `internal/activity` — but
it is visible in the process list while 7-Zip runs). The viewer asks from
the index alone: a locked entry opens the password prompt before any read,
and a rejected password reopens the prompt with the cached one forgotten.
- Virtual paths are `<archive path>/<inner>` (`VirtualPath`/`InnerOf`), so
  panel navigation code (Open, Parent, focus by name) works unchanged.
- `List` produces `fsys.Listing` rows, with `..` at the root pointing to the
  archive's folder.
- `panel.Panel.arc` switches `Load` to `loadArchive`. A refresh reopens the
  archive if its size/mtime changed. If it can't be read any more, the
  panel falls back to its folder with a warning. `OpenArchive` and
  `LeaveArchive` enter and leave. The view adds the badge, the `▸` path and
  per-entry info.
- `archive.Extract(ctx, req, ops.Hooks)` plans the members, checks free
  space, creates folders (never through a symlink), streams each file into a
  temp file in the destination (`ops.TempPrefix`), checks the CRC through
  `archive/zip`, sets 0644/0755 and the time, and places the file with
  `ops.PlaceFile` (no replace unless the conflict hook said Overwrite).
  Results: counts, skipped, unsafe, per-item errors, `Fatal`, `Canceled`,
  `Top` (for focusing).
- `archive.Create` walks the sources (`Lstat`, links stored as links),
  excludes the output and its temp file, writes to a temp file next to the
  output and renames it at the end (with `Overwrite` only after the
  confirmation dialog).
- UI: both run as background sessions (`newSession`/`hooks`), with
  `opExtractDoneMsg`/`opZipDoneMsg` handled in `handleOpMsg`, so progress,
  `Esc`, the conflict dialog and low-space dialog are shared with copy/move.
  `refuseInArchive`/`refuseArchiveDest` guard every operation that would
  treat a virtual path as real: transfer, delete, rename, edit, search, zip.

### Viewer (`internal/textview`, `ui/viewer.go`)
- `textview.Load` reads at most `MaxBytes` (8 MiB) through a bounded reader,
  splitting lines on the fly (`MaxLines` 500 000, `MaxLineBytes` 16 KiB).
  `Classify` works on the first 8 KiB: NUL, more than 10% control bytes or
  more than 30% invalid UTF-8 means binary. UTF-16 with a BOM is decoded,
  invalid UTF-8 is replaced. `LoadFile` opens regular files only.
- Display helpers work in terminal cells: `Expand` (tabs, controls → `·`,
  ESC → `␛`), `Chunks` (wrapping), `Cut` (horizontal window), `Find`/
  `MatchRanges` (smart case).
- `ui.viewer` is a body replacement like help/search (`a.viewer`). It loads in
  a `tea.Cmd` (`viewLoadedMsg` with a sequence number) and caches expanded
  lines lazily. Scroll position is (line, wrapped row), so wrapping and
  resizing never jump; `clampEnd` stops at the end. The scroll column uses
  `internal/scrollbar`. Archive entries are read with `Archive.OpenEntry`.
- Supported text extensions are tokenized off the model loop by Chroma and
  formatted as bounded ANSI lines. `ansi.Cut` keeps token colours aligned with
  wrapped/horizontally scrolled rows; the viewer overlays the independent
  match background after syntax colour, and unknown lexers fall back to plain
  text. Advanced Search inspection seeds the viewer with the selected content
  query/line and suppresses external editing while the search view remains
  parked underneath.
- Key routing in `Update`: dialog input, then Properties, viewer, Advanced
  Search, live search, bulk rename, then panels. Search/view overlays are part
  of `uiState`, so burst handling stops when they open or close.

## Phase 6 (v0.6.0): compression, bookmarks, open with, menu, storage

Four new packages with no UI dependency. The TUI code lives in four
`internal/ui` files: `compress.go`, `places.go` (bookmarks and storage),
`open.go` and `menu.go`.

### Compression (`internal/compress`, `ui/compress.go`)
- `formats.go`: the 14 formats as data: `Format{ID, Name, Ext, Kind
  (Archive|Single), Codec, Levels, DefaultLevel, Tools, About}`. `Lookup`,
  `MatchExt` (the longest matching extension, so `.tar.gz` beats `.gz`) and
  `CheckName` (the name must end with this format's extension; another
  format's extension is an `*ExtError`, never rewritten).
- `detect.go`: `Detect(lookPath)` returns one `Capability` per format.
  Built-in formats are always available. 7Z takes the first of `7zz`, `7z`,
  `7za`, `7zr` that `proc.LookPath` finds. Otherwise `Reason` names the
  tools, plus `pkg install 7zip` in Termux. `Capability.Check(Selection)`
  refuses single-file formats for anything but one regular file. The UI
  shows the reason and never substitutes another format.
- `create.go`: `Create(ctx, Request, ops.Hooks) Result`. Every backend writes
  to a temporary file next to the output and renames it into place (with
  `Overwrite`) only when complete; cancel or failure removes it. The output
  itself (`os.SameFile`), FIFOs, sockets and devices are excluded and
  reported. ZIP goes through `archive.Create` (now with `Level`). TAR and its
  codecs use `archive/tar` with a streaming writer: gzip (stdlib), xz
  (ulikunitz), zstd (klauspost), bzip2 (dsnet), lz4 (pierrec). Single-file
  formats stream one file. Progress is byte-based (`ops.Progress.ByteOnly`).
- `sevenzip.go`: runs `7z a -t7z -mx=N -bso0 -bse2 -bsp1 -y -spd [-snl]
  [-x!…] -- OUT names…` with `proc.Start` (no shell, no `exec.LookPath`).
  `-snl` (store links as links) is passed only to 7-Zip, not to p7zip, which
  rejects it; the banner tells them apart. It runs in the parent folder
  of the sources, with a list of exclusions (`-x!`), `LC_ALL=C.UTF-8` and a
  fresh temporary output (7z would otherwise update an existing archive).
  The tool gets its own process group: cancelling kills the group, and
  stdout/stderr are drained with timeouts. This fixed a 30 s hang when
  children held the pipe.
- UI: the dialog stays kind `dlgZip` (alias `dlgCompress`) with two
  `selector` rows (`dialog.selectors`: label, value/note callbacks,
  prev/next, two keys, tap targets `hitSelPrev`/`hitSelNext`). The phase-5
  `z` tests and `phase5_check` run unchanged. The format defaults to ZIP or
  the last one used; the level is remembered per format for the session.
  Changing the format regenerates an automatic path or swaps the extension of
  an edited one.
- Long jobs (`ui/jobprogress.go`): after the dialog, `jobStartDialog` asks
  *watch it* (Enter, and Esc as the safe default) or *run in the background*
  (`b`). The job's state (`compressProgressState`, `videoProgressState`) is kept
  in `App.compressJobs[id]` / `App.videoJobs[id]`, keyed by task id, and
  `App.compressProgress` / `App.videoProgress` are only *the window that is
  open* — so `Esc` in the window (`leaveJobWindow`) hides it while the job keeps
  running, `⏎` in the task list (`showJob`) opens it again, and several jobs can
  run side by side with their own bar and summary. `c` is the only key that
  stops work; `cancelTask` marks the job canceling so the window can say it is
  waiting for a safe stop. The window's buttons are two real buttons for the
  same reason: the neutral *Leave it running (Esc)* is the highlighted default
  and never stops anything, and *Cancel (c)* is the only one that does.
- Esc is never a task kill: `handleKey`'s `browse.cancel` arm only cancels a
  running *panel load* (or leaves an archive). Stopping a task from the panels
  is `browse.interrupt` (`^C`) alone, or `c` in the task view / a progress
  window. `noticeEscDismisses` follows: a running task no longer makes the
  notification keep Esc for itself, because Esc cannot disturb the task.

### Video conversion (`internal/video`, `ui/video.go`)
- `video.go`: the data and the detection. `Mode` is `shrink` (re-encode
  H.264/AAC) or `repackage` (stream copy into MP4 with `+faststart`);
  `Qualities` is the CRF ladder (20/23/28) and `ScaleChoices` the optional
  longest-side cap (1080/720/480, `force_original_aspect_ratio=decrease`, even
  sides, never enlarging). `Detect(lookPath, custom)` prefers the path from
  Settings, then every name in `Tools` on `$PATH`, and runs the program once
  (`-version`) for the version; `Capability.Check(n)` refuses what it cannot
  do. `Request`/`Result`/`FileResult` mirror the compression ones so the UI
  and the task list can treat both alike.
- `run.go`: `Run(ctx, Request, ops.Hooks) Result`. It validates first (absolute
  paths, `.mp4`, never the source, one source for a repackage), probes each
  source with `ffprobe` (`-show_entries …`), reserves a temporary file in the
  destination folder, then starts FFmpeg with `proc.Start` (no shell, its own
  process group) as `ffmpeg -nostdin -hide_banner -loglevel error -progress
  pipe:1 -stats_period 0.3 -y -i SRC … -movflags +faststart OUT`. Progress is
  `out_time_ms` against the probed duration, re-expressed as
  `ops.Progress{Phase: "compressing", ByteOnly: true}`, the shape the existing
  progress dialog already renders. A job has exactly one source: several
  marked videos are converted as a batch, one job each (the UI expands the
  selection, numbering output names that would collide), which is why one
  failure cannot take the others down. Only a successful exit publishes the file (`ops.PlaceFile`, honouring `Overwrite`);
  cancel kills the group and every path removes the temporary file. Stdout is
  drained with the same two-second grace the 7-Zip backend uses, so a helper
  holding the pipe cannot hang the job.
- UI: `ui/video.go` is the dialog (`dlgVideo`, three `selector` rows — mode,
  quality, size — and a file-name field), `ui/video_progress.go` the progress
  window and completion summary (`dlgVideoProgress`), sharing the bar, the
  leave/cancel rules and the pulse with `compress_progress.go`. After the
  dialog, `jobStartDialog` (`ui/jobprogress.go`) asks whether to watch the job
  or run it in the background; the window is a view of state that belongs to
  the task (`App.videoJobs[id]`), not to the window, so `Esc` can leave it
  running and `⏎` in the task list can open it again. `V`
  (`browse.video`) is advertised only for video files, in the hint bar and the
  action menu. The defaults live in `settings.VideoPrefs`
  (`video.tool/mode/quality/width`), and Settings → *Video* shows the detected
  program with its version.

### Packages (`internal/pkgs`, `ui/pkgsview.go`)
- `pkgs.go`: detection and plans, no UI import. Detection is a pure function of
  an injected environment (`Env{GOOS, Getenv, LookPath, ReadFile, Geteuid}`) so
  every distribution is testable without the program installed: Termux
  (`TERMUX_VERSION`, `PREFIX` containing `/com.termux/`, `GOOS=android`) →
  Windows (`msiexec`) → `os-release` (`ID`/`ID_LIKE`, matched
  case-insensitively against the raw file so `PRETTY_NAME` keeps its case) →
  the programs on `$PATH` in an order that cannot be confused (`apk`,
  `pacman`, `apt`, `dnf`/`rpm`). The elevation program is looked up once
  (`sudo`, `doas`, `pkexec`) and none is needed when the effective user is
  root.
- **A plan is data**: `Plan{Action, Commands, NeedsFile}` with
  `Command{Argv, NeedsRoot, Why}`. `Plan.String(sudo)`, the confirmation
  dialog and `Run` all read the same commands, and `Run` executes them in
  order, stopping at the first failure, with no shell and `sys.Sudo` in front
  of the ones that carry `NeedsRoot`.
- **Files are matched to the manager** (`Manager.accepts`), so a `.rpm` on a
  Debian system is a refusal naming the format that system takes, not a
  failing subprocess. An AppImage bypasses the manager: the plan is a
  `install -Dm 0755` into `UserAppsDir()`, never elevated.
- `run.go`: `Installed` is one subprocess per manager (`dpkg-query -W`,
  `pacman -Q`, `rpm -qa`, `apk info -v`) parsed per manager; `Run` captures
  each command through an `os.Pipe` (one reader goroutine, bounded buffer, the
  tail kept), starts it in its own process group with `proc.Start` and kills
  the group on cancel, and records every command as a `$ …` heading so the
  task's details read like a terminal session. The child environment strips
  `LANG`, `LC_ALL`, `DEBIAN_FRONTEND` and `DNF*` and sets
  `DEBIAN_FRONTEND=noninteractive`, `DNF_NONINTERACTIVE=1`, `LC_ALL=C.UTF-8`,
  `TERM=dumb`, so a manager cannot open a full-screen question into a pipe.
- UI: a full-body overlay (`uiState.pkgs`) with two tabs — the installed list
  (filter field, remove, reload) and the repository query (search, install by
  name, refresh lists, upgrade). Letters act on the list on both halves and
  `u` puts the cursor in the field: a field that always listened would swallow
  `d` (remove), and a key that always acted would make a package called
  "install" impossible to type. The confirmation is `dlgPkgPlan`, showing the
  numbered commands with the elevation program, one line of reason each and a
  `Program` line with the full path of every program; the same dialog serves
  `I` on a package file in the panels. A confirmed plan is an ordinary
  `opSession` with the usual hooks, so it appears in the task list, is
  cancellable there or with `Ctrl+C`, and reports through one `taskResult`
  notification; closing the screen does not cancel it. The detected system
  and the elevation program are named in the screen's top-right corner, and
  the installed list is re-read after a successful install, removal or
  upgrade.

### Bookmarks (`internal/bookmarks`, `ui/places.go`)
- `ConfigDir`: `$TWINPANE_CONFIG_DIR`, then `os.UserConfigDir()/twinpane`,
  then `~/.twinpane`. `Store` keeps `[]Bookmark{Name, Path}` in
  `bookmarks.json`. Every change re-reads the file, applies the change and
  writes a temporary file (0600, fsync) renamed over the old one. A corrupt
  file gives a `*CorruptError` and a read-only store, so it is never
  overwritten. `Same` compares cleaned paths and their symlink-resolved
  forms. `Check` classifies a path as OK, Missing, NotFolder or Unreadable;
  the UI marks the row and refuses to navigate elsewhere.
- UI: a `dlgBookmarks` list with `listActions` (`a`, `r`, `d`: keys that act
  on the highlighted row, shown as hint chips) and `listEmpty` text. Rename
  and remove are separate dialogs that return to the list.
  `Options.BookmarksPath` overrides the file (tests).

### User preferences (`internal/settings`)
- `settings.json` shares the bookmarks configuration directory and is written
  atomically with mode 0600. The versioned schema (v1) persists: the global
  hidden-files flag, startup folders and starting panel, the default sort
  (key, direction, directories-first), focus preview, notification
  corner/duration, theme preset, preferred editor/tips, mouse, viewer
  wrap/numbers, and the compression default format plus per-format levels.
  `Save` refuses a damaged or newer-version file (checked by reloading it
  first); `Reset` is the deliberate force-rewrite used by the recovery path.
- The UI loads the file in `New` before the panels' first listing;
  `applyPreferences` installs the values, `currentPrefs`/`savePrefs` write
  them back on every change (`toggleHidden` included), and
  `syncPanelsWithPreferences` pushes panel-affecting values to both panels.
  `Options.StartDir` overrides the saved startup folders (tests/embedders),
  the effective mouse is `flag && preference` (decided in `main`, since the
  program option is fixed at startup) and tips are `flag && preference`.
  The Settings screen (`internal/ui/settings.go`, `F9`/`Ctrl+S`/menu) edits
  all of it live where possible and renders the corruption banner plus the
  `r` reset confirmation. It is not a full-screen view: `View` composites
  the window with the same `overlay()` used for dialogs, so it floats,
  centred and backdrop-dimmed, over the panes behind; taps map through the
  box rectangle that `settingsView` records each frame (like
  `renderDialog`), and `settingsBody(inner)` lays rows out at the window's
  inner width with a blank line between sections. The command passes the path through
  `Options.SettingsPath` so tests can use an isolated file.

### Theme presets (`internal/theme`)
- `Theme` holds every Lip Gloss style. `build` fills it from a `scheme` — the
  greys and the outcome colours (text, soft, muted, dim, faint, edge, lineNo,
  selected, input, button, chip, backdrop, ok/warn/err/link/exec and the
  `on…` foregrounds that sit on a filled surface) — plus a `palette` for what
  a preset actually chooses: the accent and the cursor colour. `darkScheme`
  is the historic look (`scheme.light` false), `lightScheme` is for a light
  terminal: dark text on the terminal background, pale borders and deeper
  green/amber/red. A `Theme` built as a literal still works:
  `SelectedRow` falls back to `darkScheme` when no scheme was recorded.
- `presets` is the only list: name, palette and which scheme. `PresetNames`
  returns it in settings order (the Settings row cycles through it),
  `Preset(name)`/`Default()` build one, and an unknown or empty name is
  reported so `ui` can fall back to `Default()`.
- `theme_test.go` holds the presets to it: names are unique and `default`
  stays first, every preset builds, the default keeps the original accent and
  greys, every preset's text, muted text, accent, chip, cursor row, path bar,
  text field, button, selection and outcome colours clear a WCAG contrast
  ratio against the background it assumes, light presets really use
  `lightScheme`, and `SelectedRow` keeps marked rows readable. Adding a theme
  is one line in `presets` plus that test staying green.

### Key bindings (`internal/keybinding`, `ui/keybindings.go`)
- `Actions()` is the registry: every key TwinPane uses, in file order, grouped
  by section (`browse`, `dialog`, `list`, `filterList`, `input`, `viewer`,
  `search`, `searchList`, `advanced`, `tasks`, `activity`, `props`,
  `bulkRename`, `help`, `settings`, `compare`, `comparePlan`, `folderSize`,
  `live`). Each entry keeps its defaults, a description and the compact label
  the help screen shows while the action is unchanged (`c/F5`); a changed
  action is labelled from its real keys instead, so a label never names a key
  that no longer works. `Essential` actions fall back to their defaults when a
  change would leave them without a key, and `Shadow` marks the few actions
  whose keys intentionally repeat inside a section (`compare.retry`,
  `props.apply`/`props.press`/`props.toggle`), where dispatch order decides.
- `Parse` accepts a single character, a named key (`enter`, `pgup`, `f5`, …)
  or a `ctrl+`/`alt+`/`shift+` combination and returns the canonical
  `tea.KeyMsg` string (`ctrl+i` is `tab`, `ctrl+m` is `enter`; letters are
  case-sensitive). `New(custom)` resolves the defaults against the overrides:
  a missing action keeps its default, `[]` disables it, unusable keys are
  skipped with a warning, and one key belongs to one action per section (the
  first in registry/file order keeps it).
- `Load` reads the shared configuration folder (`bookmarks.ConfigDir`, so
  `$TWINPANE_CONFIG_DIR` applies), writes the complete default file when it is
  missing (0600, atomic), appends actions a newer version added without
  touching existing values, and reports a damaged or newer file as a
  `*CorruptError` without rewriting it. The generated file is JSON with `//`
  comments: every binding carries a hint written for a reader who does not
  know the program (the section's title as the place, `Action.Hint` — falling
  back to `Desc` — as the effect). `stripComments` removes whole-line and
  trailing comments outside string literals before decoding, so the comments
  cost nothing and users may add their own; the location to append to is found
  by brace matching, and one trailing comment on the last binding moves the
  separating comma in front of it. A file with no comments at all is rewritten
  once in the documented form (values preserved). `Options.KeybindingPath` and
  `Options.Bindings` override the file (tests, embedders).
- The UI builds its `KeyMap` (browse help sections) from the set, and every
  overlay asks `App.is(action, msg)`; hint chips, the action menu and dialog
  rows that re-send a shortcut take the configured key and label, so a tap
  synthesises the key that is actually bound. `reloadBindings` re-reads the
  file for the Settings **Keys** row and reports the result on the status line
  and in the activity log.

### Operation history (`internal/history`, `ui/history.go`, `ui/historyview.go`)
- `history.json` sits next to `settings.json` (same config directory) and holds
  `{"version":1,"sessions":[{ID, Started, Version, Operations:[…]}]}`. A
  session is one TwinPane launch; its operations are stored newest first, and
  sessions are sorted newest first on load. A record keeps the operation type,
  status, start/finish times, source paths, destination, affected items, a
  one-line summary, the tool result (rclone exit code), the error lines,
  optional details and the file/folder/link/byte counts.
- `Store` (`Open`, `Memory`, `Start`, `Finish`, `Add`, `SetLimit`, `Sessions`,
  `CurrentID`, `Err`, `ReadOnly`) keeps everything under one mutex, so
  concurrent background tasks can neither interleave writes nor see partial
  state. Every change writes the whole file through a temporary file in the
  config directory, `fsync`, `rename` and mode 0600, and re-stats the file to
  detect (and merge) sessions another instance wrote meanwhile. Records are
  capped (32 sources, 64 items in the store, 512-byte strings) and the file is
  bounded by the retention limit, a per-session cap and a 4 MiB ceiling.
- Statuses are `running`, `success`, `partial`, `failed`, `canceled` and
  `interrupted`. Loading rewrites `running` to `interrupted` (and adds a note)
  so an operation killed with the process never claims success; the record
  carries no finish time and no duration. Unknown statuses in a hand-edited
  file are treated the same way. Damaged files are renamed to
  `history.json.corrupt-<timestamp>` and reported; a file with a newer format
  version is loaded read-only and never replaced.
- Recording hooks: `newSession` starts a record (`historyBegin`), `finishTask`
  finishes it (`historyComplete`) — so every terminal path of every background
  task (success, failure, cancel, partial, low-space refusal) is recorded once
  — and the finish handlers (`finishTransfer`, `finishDelete`, `finishZip`,
  `finishExtract`, `finishCloudOp`, `finishCloudDelete`, `finishSync`) attach
  counts, error lines and the rclone exit code (`cloud.Error.Code`).
  Foreground work (rename, bulk rename, Properties rename/permissions, New
  file, New folder) calls `recordRename`, `recordBulkRename` or
  `recordNewItem`. Progress updates are never recorded.
- UI: the history is not a screen of its own. The Tasks screen (`t`) shows one
  continuous list, built by `buildTaskEntries` (`ui/historyview.go`): a
  "This run" section (active tasks pinned first, then finished tasks and
  unlinked records newest first) followed by one section per earlier run,
  newest first, each under a heading that names the run's date/time and counts.
  A run with no rows is skipped and the "nothing yet" line is drawn only when
  the whole list is empty. Entries are cached on the store's `Revision()` plus
  `taskManager.liveRev`, so live progress repaints never rebuild the list and
  the rows read the running `opSession`s directly.
- Selection is one cursor over both kinds — a task id or a
  `(run, operation)` pair (`selectTaskEntry`, `moveTaskSelection`,
  `ensureTaskSelection`, `jumpTaskRun`) — so the details panel follows a live
  task or a recorded operation without switching views. Rows are rendered by
  `taskRowLines` and `recordRowLines` through the same `sectionBox` chrome,
  with the same body height, the same right-edge scrollbar and a list window
  that keeps the cursor visible; below ~46 columns both collapse to two-line
  rows. Recorded rows are read-only: `cancelSelectedEntry` and
  `clearFinishedEntries` refuse them with a status line, `watchSelectedTask`
  opens nothing, and `taskFooterHints` lists only what the selected row can do.
  `x` clears this run's finished tasks and remembers their record IDs in
  `taskManager.cleared`, so the record of a cleared task does not come back as
  a row; earlier runs are never touched. `Options.HistoryPath` overrides the
  file (tests) and empty keeps the records in memory only.
- The retention limit is one field of `settings.Preferences`
  (`HistorySessions`), seeded into the store at startup, edited either by
  `+`/`-` in the Tasks screen or by the **Operation history → Runs kept** row
  of the Settings screen, and written with the rest of the preferences
  (`App.currentPrefs`) — never as a settings file of its own. `r` on the
  Settings screen also brings the store's limit back to the default.

### Live progress window (`ui/live.go`, `ui/taskmode.go`)
- "Stay and watch" (`taskmode.go`, `modeLive`) and `⏎`/`w` in the Tasks screen
  both open the same view of one `opSession`; nothing about the operation or
  its progress tracking changes, and the window reads the live session on every
  frame.
- It is an overlay, not a screen: `View` composites it with the same `overlay()`
  used for dialogs and the Settings window, above the panes (and above a task
  screen it was opened from), so the directory behind stays visible, dimmed,
  and returns unchanged when it closes. Notifications are drawn on top of it
  afterwards, and a conflict/free-space dialog still overlays the window.
- Size: the box is as wide as its longest line, capped at `min(width-6, 74)` and
  at the terminal width on narrow screens, then reflows its body to that inner
  width; height is its content capped at `height-4`. Anything left over scrolls
  (`↑↓`/`PgUp`/`PgDn`/wheel) with `scrollbar.Cells` drawn on the right border,
  so a short phone terminal shows the bar first and the result last.
- `liveBody` renders the progress bar, item/byte counts, up to three sources
  (then "… N more"), the target, the current item, the elapsed time, the last
  error and, once finished, the result and its details. Paths wrap with
  `wrapPath`, which breaks after a separator and only hard-breaks a single
  segment that is wider than the box.
- Keys stay with the window while it is open: `Esc`/`q` close it (a still-running
  task keeps running and announces itself with a notification), `⏎` closes a
  finished one, `c` cancels, `t` swaps to the Tasks screen. `liveHints` shows one
  close chip (`Esc close`) even though both `⏎` and `Esc` close it.

### Open / Open with (`internal/opener`, `ui/open.go`)
- `filetype.go`: `ByName` (an extension table) and `Sniff` (magic bytes:
  images, audio, video, PDF, ZIP-based documents and APKs, ELF/scripts,
  text). `Detect` uses the name first and sniffs when it is unknown or
  generic. `Kind.Media()` covers image to document.
- `opener.go`: `DetectPlatform(Env{Getenv, LookPath, GOOS})` gives
  `termux-open` (Termux), `xdg-open` (only with `$DISPLAY`/`$WAYLAND_DISPLAY`),
  `open` (macOS) or none, with `Why`. `DefaultArgv` returns `termux-open --
  FILE`; `ShareArgv` returns `--send --`. `Choices(type, path, zip)` builds
  the Open-with list (at most 9, so `1`–`9` reach all; disabled entries carry
  `Why`). "Open as" uses only fixed content types without spaces or `*`,
  because `termux-open` passes `--content-type` to `am` unquoted.
  `Prefers(type)` decides when `Enter` uses the app.
- `launch.go`: `Launch(argv, wait)` starts an absolute path with
  `proc.Start`: `Setsid` (new session, no controlling terminal), stdin and
  stdout on `/dev/null`, stderr on a pipe. It waits up to 3 s; a non-zero exit
  becomes an error with the last stderr line, and a program still running is
  reaped in the background.
- UI: launches run in a `tea.Cmd` through `App.launch` (`Options.Launch` in
  tests) and report with `openDoneMsg`. Termux wording is "handed to
  Android", because `termux-open` exits 0 even when no app handles the file.
  "Run a program…" uses `editor.SplitArgs` and `App.lookPath`, then an
  `exec.Cmd` with an absolute `Path` run through `editor.Process` and
  `execFn`, like the editor. The hint bar uses a 5 s platform cache
  (`cachedPlatform`), because it renders on every frame; actions detect
  afresh.

### Action menu (`ui/menu.go`)
- `menuEntries()` builds the entries for the context: normal panel, a single
  file or folder, a selection, inside an archive. Each entry has a `send`
  key that is re-dispatched through `handleKey`, so existing checks and
  confirmations run unchanged, or a menu-only `run` (Share, removing the
  folder's bookmark). The list is "keyed" (`listItem.key`): letters pick
  and digits do nothing. Delete is `danger` and last.
- Mouse: a tap on the TwinPane badge (title row) opens it, at any width.
  The `M menu` chip is appended after all earlier hint chips, so
  narrow-screen hint bars are unchanged.

### Storage (`internal/storage`, `ui/places.go`)
- `Stat(dir)`: one `statfs` (`statfs_linux.go`; other systems return
  `ErrUnsupported`) plus `/proc/self/mountinfo` (`ParseMountinfo` decodes
  octal escapes; `FindMount` picks the longest mount point containing the
  symlink-resolved path, and the last of equal ones). `Info` methods:
  `HasSizes` (Total > 0), `Used` = Total − Free, `Reserved` = Free − Avail,
  `Percent` = Used ÷ (Used + Avail) like `df`, `FSType` (mountinfo, or the
  statfs magic number), and `ReadOnly`. Each part has its own error
  (`SizeErr`, `MountErr`), and the UI labels each missing value
  "unavailable (reason)".

### Hints, help, keys
- New `KeyMap` fields `OpenExt` (`o`), `OpenWith` (`O`), `Menu` (`M`),
  `Bookmarks` (`b`), `Bookmark` (`B`), `Storage` (`i`). Help has an "Open &
  places" section in the left column, so the right column still ends with
  `q quit` at 80×24. Mouse help gains "tap title".
- Browse hints: the new chips (`M menu`, `o/O open with`, `b bookmarks`,
  `i storage`) come after `q quit`, so every earlier chip keeps its place at
  every width (tests at 100 and 110 columns). `z zip` became `z compress`;
  `⏎ open` replaces `⏎ view` for media when an opener exists. Dialog hints
  show selector keys (`↑↓ format`, `PgUp/PgDn level`), `a-z pick` for menus
  and list actions.

## Phase 7 (v0.7.0): help screen, editor confirmation

### Editor confirmation (`ui/edit.go`, `ui/archive.go`)
- **Root cause of the reported "Open With" auto-open:** the card a double tap
  showed was the Phase 4 save/quit card (`dlgEditTip`). `showEditTip`
  returned `tea.Tick(2.5 s)` → `editTipMsg`, and `editTipElapsed` ran the
  card's first button (launch) if the card was still open. So idle time alone
  started the editor. The binary warning (`dlgBinary`) never had a timer,
  which is why binary files behaved differently.
- The timer and its state (`editTipMsg`, `editTipDelay`, `tipSeq`,
  `editTipElapsed`) are removed. The card is a plain dialog: only its buttons
  (Enter on the focused one, or a tap released on the same button it was
  pressed on, after `dialogGuard`) or Esc close it. Both button closures
  first check `a.dialog == d`, so a stale reference to a closed or replaced
  card can never launch.
- `editPathsAsk(paths, choose, ask)`; `editPaths` = `ask=false`. The panel
  double tap (`openFile(…, tap=true)`) passes `ask=true`. `ask` is passed
  through `confirmBinaryThenEdit` → `runEditor`, and the card shows when
  `ask || (EditorTips && !tipsShown[tipKey])`. Binary files get `dlgBinary`
  first, and its "Open anyway" passes `ask=false` (the warning already was
  the decision). The Open-with "Edit" row, the chooser, the viewer/search `e`
  and the bulk-rename editor are explicit choices: `ask=false`.
- Without editor tips the card omits the save/quit lines. The title is always
  `Open <file> in <hint.Name>?`, so it follows whatever editor is resolved.

### Help screen (`ui/help.go`)
- Before, `helpView` rendered the whole bordered box and then sliced
  `lines[helpScroll:helpScroll+h]` out of it, so the borders, title and
  footer scrolled away with the content.
- Now the frame is assembled row by row: the top border (title, `/ filter`
  or `filtering`), an optional filter row, `rows` body rows, and the bottom
  border (`first–last/total` when scrollable). Body lines are truncated or
  padded to the inner width (`fitCells`), and the right border of the body
  rows carries the `scrollbar.Cells` thumb.
- The size is fixed from the **unfiltered** content and the screen:
  `interior = min(len(full), h-2)` (at least 2 when possible). The width is
  the natural content width clamped to `width-4`. While filtering, the filter
  row takes the first interior row, so the outer frame never changes. The two
  columns are used at ≥ 80 columns when they fit; otherwise the sections are
  stacked and long rows wrap below their key label.
- `syncHelpLayout()` recomputes this state before every help key or tap.
  Bubble Tea renders on a timer, so the old code could decide "scroll or
  close?" from a stale `helpScrollable` (e.g. `j` right after `?` or after a
  resize closed the help).
- Filter: `helpState{filter *lineInput, typing bool}`. While typing, `Update`
  routes the raw key message to `helpKey` before the burst logic (like
  dialog text fields), so bursts and pastes go into the field and nothing
  reaches the panels; ctrl+c still quits. `helpEntries` groups each row with
  its continuation rows (empty `Help`) and builds a lower-case haystack:
  section title + label + description + `Binding.Keys`. All query words must
  match. Results are one column grouped by section, with a no-match message.
  Everything is rebuilt from `helpSections()`/`mouseHelp`/`editorHelp()` on
  each render, so the data is never modified. `openHelp`/`closeHelp` reset
  the filter.
- Keys: typing: Enter keep, Esc clear, Backspace on empty leave, ↑↓ PgUp/PgDn
  scroll, everything else edits. Not typing: `/` edit, Esc clears an active
  filter, then the old rules (scroll keys scroll when scrollable, any other
  key closes). Mouse: wheel scrolls; a tap on the top border / filter row
  starts the filter; any other tap closes (as before). `helpScreenHelp` adds
  a "Help & dialogs" section that documents this in the help itself.

## Phase 8: distribution (first public release, v0.7.0)

No program behaviour changed. The Go module path became
`github.com/ThatOn3Gu7/TwinPane` (so `go install …/cmd/twinpane@latest`
works), and the Linux-on-Android notice in `main.go` now refers to "the
android-arm64 build".

- **One source of names:** `build.sh` defines the targets and file names.
  `./build.sh list-assets` prints them, and `./build.sh release` writes
  `dist/release/twinpane-vX.Y.Z-<os>-<arch>.tar.gz` (`.zip` for Windows),
  each with a single folder `twinpane-vX.Y.Z-<os>-<arch>/` holding
  `twinpane`, `LICENSE` and `README.md`, plus `SHA256SUMS`. The archives are
  reproducible: fixed order, owner 0/0, and mtimes from `SOURCE_DATE_EPOCH`
  (otherwise the last commit time). `android/arm64` is built with
  `GOOS=android`, because Termux kills `GOOS=linux` binaries (see v0.3.1).
- **Installer (`scripts/install.sh`):** POSIX sh. It detects the target
  (Termux/Android before Linux, Rosetta on macOS) and resolves the version
  through the GitHub API (or `--version`, which skips the API). It
  downloads with curl or wget into `mktemp -d` and checks the package's
  line in `SHA256SUMS` (sha256sum, shasum or openssl). It extracts only
  `<folder>/twinpane`, checks the ELF/Mach-O magic, copies the program to a
  staging file in the destination folder, and installs it with `chmod 0755`
  plus an atomic `mv -f`. A trap removes temporary files on every exit.
  Because POSIX sh has no `local`, every helper uses its own variable names.
  `TWINPANE_API_BASE` and `TWINPANE_DOWNLOAD_BASE` redirect it to a mock
  server for tests.
- **Tests (`scripts/test_install.sh`):** a python mock of the API and
  download URLs, fake `uname` and `sysctl`, and PATH sandboxes with
  curl only, wget only, both or neither. Every case runs under dash and bash
  with its own HOME and TMPDIR. With `RELEASE_DIR`, the real packages are
  installed too. It also checks that the README and the release workflow
  use the names from `build.sh`.
- **Workflows:** `ci.yml` (push/PR, also called by the release workflow)
  runs gofmt, vet, `go test -race`, shellcheck, the installer tests and
  `./build.sh`. `release.yml` (tags `vX.Y.Z`) has four jobs: test → build
  (tag/VERSION/CHANGELOG checks, packages, type checks, reproducibility,
  real-package installer run, notes from `scripts/release_notes.sh`) →
  smoke (`--version` and a real installer run on Linux ARM64, macOS ARM64
  and macOS Intel runners) → publish (draft, upload, then publish; the only
  job with `contents: write`). Actions are pinned to commit SHAs. Details
  are in [RELEASING.md](RELEASING.md).
- **The trash is not the desktop's.** `ops.DefaultTrasher` always returns the
  managed `TrashStore`, on Android too, so a delete in Termux is reversible
  like anywhere else; `NoTrash` is only reached when no home directory is
  known or the folder cannot be created. The freedesktop trash was dropped
  on purpose: `.trashinfo` only covers local files on one device, and the
  retention and size caps are easier to keep honest inside one store.

## Phase 9 (v0.8.0): cloud remotes, extraction formats, new folder

### Keys
`Ctrl+R` was refresh. After asking the user, Sources took `Ctrl+R` and
refresh moved to the unused `Ctrl+L` (the usual "redraw" key); the help,
hints, menu, error panels and tests were updated. `n`/`F7` (new folder)
were unused. The bulk-rename dialog's own `Ctrl+R` (regex toggle) is
dialog-local and unaffected.

### rclone (`internal/cloud`)
- **Process:** every call is `proc.Start` of the detected rclone binary with
  an argument vector (paths after `--`, `remote:path` built by `Path.Arg`),
  `--ask-password=false` and closed stdin, so rclone never waits for input.
  Cancelling a context sends SIGINT to the process group
  (`proc.Child.InterruptGroup`, new) so rclone removes partial files, then
  `KillGroup` after `Client.Grace`. stdout and stderr are bounded buffers.
- **Errors:** `explain` maps the exit status and rclone's JSON/text log
  lines to an `ErrKind` and a hint (for example the exact
  `rclone config reconnect NAME:`). `Fatal` kinds (unknown remote, locked
  config, login, network, cancelled) stop multi-item operations at once.
- **Listing:** `lsjson` (exit 3 → not found); names are sanitised only for
  display, never for the arguments.
- **Transfers:** `Transfer` takes `ops`-style requests and hooks (`Progress`,
  `Conflict` decisions, `Result`), so the UI reuses the local progress box
  and conflict dialog. Files use `copyto`/`moveto`; folders use `copy`/`move`
  with `--create-empty-src-dirs`. New items get `--ignore-existing` (an item
  appearing meanwhile is kept and reported); an Overwrite decision uses
  `--ignore-times`; a folder Merge first lists both sides (`ListFiles`),
  asks per conflicting file, copies the new files with `--ignore-existing`
  and the files chosen for overwriting with `--ignore-times
  --files-from-raw` (one name per line, so any character works). Progress comes from
  `--use-json-log --stats` lines; counts come from the pre-scan, because a
  server-side move reports zeros.
- **Mkdir** checks the target first and never touches an existing item.
  Delete uses `deletefile` or `purge`.
- **Rename** decides from the parent folder's listing (`renameCheck`), not
  from a lookup of the new name: on a case-insensitive remote `lsjson
  --stat A.txt` finds `a.txt` itself, on a case-sensitive one they are two
  items, and TwinPane cannot reliably tell which kind a remote is (the
  `local` backend reports case-sensitive even on Android's case-insensitive
  shared storage). An exact name match blocks; another item equal to the new
  name ignoring case blocks too (refusing a rename that a case-sensitive
  remote would allow loses nothing); changing only the case of the item's own
  name is allowed; a missing or duplicated source (Drive allows duplicate
  names) is refused. File renames that are not case-only add
  `--ignore-existing --error-on-no-transfer`, so a file appearing after the
  check is kept (exit 9 → `KindExists`). Folders can't use that: `moveto`
  merges into an existing folder and reports no transfer even after moving
  one, so for them the listing check is the protection. Before v0.8.0 was
  released, the check was `exists(dst) && !strings.EqualFold(old, new)`,
  which let `a.txt → A.txt` through when both existed on a case-sensitive
  remote; real rclone then left only one of the two files.

### Panels (`internal/panel`)
A panel has an optional `rem *RemoteSource` (client + remote). `OpenRemote`
/ `OpenRemoteAt` list in the background with a cancellable context
(`CancelLoad`, `Esc`); the panel state is replaced only when the listing
succeeds, so a failed open leaves the panel where it was (`LoadedMsg.Rem`
carries the failure). `GoLocal` returns to `lastLocal`. A refresh whose
folder vanished climbs to the nearest existing parent; other refresh
failures show an error panel (`^L retry · ^R sources`). The path line shows
a `CloudBadge` with the remote name, and a `LocalBadge` on local panels
while the other panel is remote.

**Loading spinner.** Every load starts with `beginLoad(label)` (local,
archive and remote alike), which records the label and start time;
`Apply` clears them. `ui.App.Update` schedules one `tea.Tick` of 100 ms
(`spinTickMsg`) whenever a panel is loading and none is pending
(`App.spinning`); the tick calls `Panel.SpinnerTick` (next braille frame,
elapsed time) and the next one is scheduled only if a panel is still
loading, so nothing runs while idle. The path line shows the frame at once;
the info line switches to `⠹ Loading <label> … Ns · Esc cancels` after the
first tick (at once in an empty panel), so loads that finish immediately
don't flash it. In narrow panels the Esc hint, then the seconds, are
dropped. The synchronous `drain` test helper drops `spinTickMsg`, because
it runs commands one at a time.

### UI (`internal/ui/cloud.go`)
The Sources dialog lists remotes asynchronously. On a remote panel a key
whitelist applies (`remoteUnsupported`): view, edit, open, properties,
compress, extract, find, bookmarks and storage are refused with a hint.
Copy/move with a remote side go through `beginTransfer` → the existing
conflict dialog → `cloud.Transfer` in a session like the local engine.
Bookmarks stay local-only (`places.go`). Without rclone the picker shows
`cloud.InstallHint` (Termux: `pkg install rclone`); with no remotes it
explains `rclone config`.

### Extraction (`internal/archive/formats.go`, `extract_more.go`)
`Detect` identifies the format from magic bytes (ZIP, TAR, gzip, bzip2, xz,
zstd, lz4, 7z, RAR; a compressed stream is checked for a TAR header inside).
`ExtractAny` dispatches: ZIP to the existing extractor, TAR and compressed
TAR to a streaming reader, single compressed files to one output file, 7Z
and RAR to 7-Zip. All of them share `place()` and `prepareDest` from
`extract.go`: names are checked (no absolute paths, `..`, or writing
through symlinks), each file is written to a temporary name and renamed
when complete (via `ops.PlaceFile` for conflicts), links and special files
are counted instead of created, and duplicates keep the first. 7-Zip runs
via `proc` with closed stdin (`-bsp1` progress) into a staging folder
`ops.TempPrefix+"x-*"` inside the destination, whose files are then placed
with the same rules.

**Links in 7Z/RAR (`sevenzip_list.go`).** The staging folder is not enough
on its own: 7-Zip writes there itself, so a link `d -> /etc` followed by a
file `d/passwd` is 7-Zip's problem before TwinPane sees anything. Measured
behaviour: p7zip 16.02 creates absolute and `../` links verbatim; 7-Zip 21.07,
22.01 and 23.01 refuse them ("Dangerous link path was ignored", exit 2), so
any archive with such a link failed as a whole; 25.01 and 26.04 rewrite
absolute links into the output folder but still refuse `../` ones (exit 2).
So `run7z` first lists the archive (`7z l -slt`, parsed by `parseList7z`):
entries whose Unix mode is `l…`, whose Windows attributes contain `L`
(reparse point), or that have a `Symbolic Link`/`Hard Link`/`Link`/`Copy
Link` value are links. They are excluded by exact name, one `-x!NAME`
argument each after `-spd` (no wildcards). A `-x@listfile` was rejected
because 7-Zip trims leading and trailing spaces from list-file lines. Entries
below an excluded link are skipped by 7-Zip with it and counted as unsafe
(`countBelow`; the listing may name the link after them). Exact names need
an unambiguous listing: 7-Zip 21+ prints control characters as `_` (a
mismatch then falls back to 7-Zip's own refusal, so it fails closed), while
p7zip prints names raw, so a crafted name can add lines. Every entry of a
listing has the same keys in the same order, so a broken pattern or a
repeated key marks it ambiguous. A repeated key is still inspected, because
the real `Attributes` line of a link follows any faked one. Because exclusion
can't be proven exact on old builds, a 7-Zip older than 21 (banner version)
refuses every archive that contains a link. Beyond 128 KiB of exclusion
arguments none are passed, and 7-Zip's own checks decide (fail closed).
`explain7z` reports a refused link as such.
The codecs are used directly (`archive` cannot import `compress`, which
imports `archive`). In the UI, `x` on a local file calls `Detect`, refuses
unknown formats with `archive.Supported`, and asks for 7-Zip when needed.

### Installer output (`scripts/install.sh`)
Presentation only; downloads, verification, detection and options are
unchanged. `setup_colors` (NO_COLOR > FORCE_COLOR > a terminal that is not
`TERM=dumb`), `banner`, `step` (`==> [N/5]`), `ok`/`info`, `warn` and `die`
on stderr (`die` keeps the `twinpane-install: error:` prefix). The download
shows curl's `--progress-bar` or wget's `--show-progress` only on a
terminal. `check_required` names every missing tool at once;
`report_optional` lists rclone, fd, 7-Zip and the editor with Termux or
Linux install hints. INT/TERM/HUP traps print that nothing was changed and
exit 130/143 after the cleanup trap removed the temporary folder.

### Tests
- `cloud`: a fake rclone (the test binary itself, re-executed with
  `TWINPANE_FAKE_RCLONE=<mode>`) for failures (expired login, offline,
  unparsable output, hangs for cancellation) and for rename on simulated
  case-insensitive remotes, duplicate names and late arrivals
  (`rename_test.go`), and real rclone with local/alias remotes in temp
  folders when it is installed (skipped otherwise; CI installs rclone and
  sets `TWINPANE_REQUIRE_TOOLS=1`, which turns those skips into failures).
  None of these tests talks to a cloud provider.
- `panel/remote_test.go` and `ui/cloud_test.go`: source switching, labels,
  failed opens, vanished folders, transfers in every direction, conflicts,
  mkdir/rename/delete and the "no rclone" / "no remotes" states.
- `archive/extract_more_test.go`, `ui/extract_formats_test.go`: every
  built-in format, damaged and truncated archives, unsafe names, links and
  FIFOs, conflicts, cancellation, and real 7-Zip when installed.
  `sevenzip_list_test.go` parses listings (modern, p7zip with injected
  lines, link kinds, malformed blocks, versions); `sevenzip_unix_test.go`
  extracts a hostile 7Z (absolute, `../` and folder links, a file below a
  link, names with spaces and wildcards) and a RAR fixture with the real
  7-Zip, and covers the old-7-Zip refusal, exact exclusion arguments,
  listing failures and refused links with a simulated `7zz` script. CI runs
  the archive tests with the distribution's 7-Zip (23.01 on ubuntu-24.04)
  and again with the latest 7-Zip release.
- `scripts/test_install.sh`: banner and steps, colour rules, the missing
  tool check, the optional-companions report (Linux and Termux) and
  interruption, under dash and bash.

## New file and New folder (v0.10.0)

`n` opens a small menu (`dlgNewMenu`) with New file… and New folder…; Menu →
the same entries. New folder calls the unchanged phase-9 `beginMkdir`
(`cloud.go`), and `F7` still binds it directly. New file is local-only:
inside an archive the menu entry is disabled, on a remote it explains that the
file must be created in a local folder.

UI side (`internal/ui/newfile.go`):

- `newFileState` holds the target panel/folder, the chosen extension and the
  two dialogs (the file dialog stays alive while the format chooser is open,
  so `Esc` in the chooser returns to it with everything typed).
- `dlgNewFile` is an input dialog with one extra selector row whose ◂ ▸
  arrows and `Ctrl+F` both open the chooser. The live `Creates: …` line is a
  `dialog.note` rendered under the input, outside the scrolling body, so it
  stays visible on short terminals.
- `dlgFormat` is a pick list with a filter field (`dialog.filter`,
  `filterLabel`, `onFilter`). `App.Update` treats filter dialogs like text
  fields, so multi-rune messages and pastes reach the filter instead of being
  split into command bursts. Keys: arrows/PgUp/PgDn/Home/End move, Enter
  picks, everything else edits the filter. `plainRows` drops the number
  column; category headings are `listItem.header` rows, rendered muted,
  disabled and skipped by cursor movement.
- The chooser rows come from `fileext.Search`: "(none)" (when nothing is
  filtered), a custom `Use .xyz` row when the filter normalises to an
  extension that is not a preset, then every matching category with its
  extensions. `pickExt` maps a row to the extension it selects.
- `renderDialog` scrolls the body in one place for every dialog: the viewport
  is `avail` rows (`avail-1` plus a `↑↓ scroll` row for text bodies), pick
  lists follow their `listCursor` so the next row appears when the highlight
  reaches an edge (`d.scroll` is derived, then clamped), and `scrollbar.Cells`
  drives an indicator drawn *over* the right border (`overlayScrollThumb`), so
  the dialog keeps its exact width and text wrapping. Hit regions use the same
  `view`/`d.scroll` window, so tapping a scrolled row picks the row under the
  pointer. Wheel events on a filtered list go through `filterKey`.
- `createNewFile` composes the name with `fileext.FinalName`, validates it
  with `ops.ValidateName` plus a base-name check, then uses `os.OpenFile`
  with `O_CREATE|O_EXCL` (never replaces anything). Errors are phrased by
  `newFileError` (exists / permission / missing folder / other) and shown in
  `dialog.errLine`; nothing is closed or retyped. Success closes the dialog,
  sets an OK status and batches `RefreshFocus(name)` for the panel with a
  refresh of the other panel, like folder creation.

Tests: `internal/fileext/fileext_test.go` (catalogue shape and uniqueness,
find/search/rank, name composition, custom-extension validation),
`internal/ui/newfile_test.go` (menu, folder flow, plain/preset/custom
creation, no stacked extensions, conflicts, invalid names, empty name,
missing folder, permission error, pastes, mouse, archive refusal, action
menu, narrow terminal) and `internal/ui/dialog_scroll_test.go` (cursor
follows the view in the chooser, wrap-around at both ends, wheel scrolling,
indicator position and presence, tapping a scrolled row, text dialogs with
their scroll row, short dialogs without an indicator, long bookmark lists).

## Notifications (`internal/ui/notice.go`)

Results of finished work are reported by a pop-up in a corner of the panel
area; prompts, refusals, progress and navigation notes stay in the status
line — and are repeated in the pop-up when the row cannot show them whole. `notice` holds the heading kind (success, warning, error, info), the
heading, the message lines, the details, the corner and the remaining time.
`App.notice` is a single slot: a newer result replaces the older one, a
repeated result restarts its countdown, and the countdown pauses while a
dialog covers it (`View` skips the pop-up entirely then, so it cannot expire
unseen).

- The countdown is drawn into the bottom border of the box rather than a
  separate row, so the box stays small; a tap pins it (`pinned` stops the
  drain) and a second tap on a notification about a background task opens the
  task list on that task.
- The box is laid out by the same helpers as the dialogs (`overlay`,
  `fitWidth`, wrapping) and shrinks with the terminal: it is drawn wherever the
  interface itself is drawn (`width ≥ minWidth`, `height ≥ minHeight`) and it
  gives up message lines before it gives up itself, so three rows — heading, one
  line, countdown — are enough. Below that the status row carries the text.
- Callers only build a `taskResult`; the operation code never draws.
- There are two producers and no third way to talk to the user, so the split is
  compile-enforced: `setStatus`/`setStatusLevel` do not exist any more.
- `setStatusRow` (formerly `setStatusLevel`) writes state into the row and
  nothing else — progress, mode and state notes, navigation, filter labels,
  counts. It also runs `noteLongStatus`, which raises a *row* message that is
  wider than the row (the row spends one cell on its space and two on the
  level's icon) in the pop-up instead, because the row cuts silently and the
  tail is often the reason.
- `noteStatus` (a thin wrapper over `noteResult`) reports a result: the message
  is logged under the line the row would have held, shown in the notification,
  and taken out of the row through `hideStatus`; if no pop-up can be drawn at
  all (a dialog owns the screen, or the terminal is below the interface's own
  minimum) the row keeps the message, so a result is never reported nowhere.
  Which surface a message uses is a property of the call, never of the
  terminal's width: a result pops up on a 200-column terminal exactly as on a
  34-column one. Every result-producing call site uses it — file operations
  (through `taskResult`), extract/compress, cloud operations and their failures,
  renames and new files, opening and sharing, bookmarks, the clipboard copy,
  finished edits, cleared tasks, the history retention, the keybinding reload,
  the focus toggle, and every refusal. Back-to-back results replace each other
  in the same box; because the row is never written for them, a retry cannot
  leave the previous answer under the new one.
- `View`'s `statusView` suppresses a row message that is character-for-character
  the text the pop-up is currently showing, as a belt-and-braces guard for the
  case where a result was written to the row while a dialog paused the pop-up:
  when the dialog closes, the box appears and the row does not repeat it.
- `noticeBoxWithin` caps the message at `noticeMaxBody` (five wrapped lines,
  marked with `…`) while the notice is unfocused. Once it is pinned,
  `noticeWidth` widens the box to `noticeWideWidth` when that saves lines and
  the height limit comes from the content area, so a tap unfolds the whole
  message instead of showing the first lines. `noticeContent` is the single
  wrapper for that, used by both the renderer and the width decision.
- Draw order: `View` composites the notification after the Settings window and
  the properties card (both report results from their own rows) and before a
  dialog, which still covers it and pauses the countdown. `handleMouse` gives a
  dialog the first claim on a tap and the notification the second, so it can be
  tapped where it is drawn.
- `noticeEscDismisses` lists every screen and panel state where Esc means
  something else — overlays, a running load, an active task, an open archive —
  and the pinned hint is built from it, so the pop-up never promises a key that
  would cancel or leave instead.

Tests: `internal/ui/notice_test.go` (kinds, wording, wrapping, pin/resume,
replacement, dialog pause, the box shrinking on small terminals) and
`notice_status_test.go` (a result popping up on any width and appearing exactly
once, three retries of a failing key staying in the box at four terminal sizes,
the history retention in the box, a long note moving out of the row, unfolding
on a tap, the keybinding reload and start-up problems, the note over the
Settings window, row messages never popping up). Tests that ask "did the app
report this?" use the `reported()`/`reportedText`/`reportedLevel`/`reportedErr`
helpers, which look at whichever surface carries the message. The test harness
drops `noticeTickMsg` like a spinner frame, so a message stays readable for the
length of a test instead of expiring while the commands drain.

## Focus mode and panel navigation history (`ui/focus.go`, `ui/nav.go`)

`Ctrl+O` is presentation only: `App.focus` narrows the drawn screen to the
active panel, and the hidden panel is never resized, so its listing, cursor,
scroll offset, selection, sort and history survive untouched. The extra width
adds the `Type` column, the breadcrumb title row and — on wide, tall terminals
— the preview pane (`p`), which reads the selected local file through
`textview`. `Ctrl+G` opens the go-to field, and `c`/`m` use the destination
chooser (`focus_dest.go`) that lists the hidden panel first and then the
folders visited this run.

`nav.go` keeps a per-panel slice of locations (local path, archive inner path
or rclone `cloud.Path`) with the cursor entry and scroll offset. `[`/`]` and
`Alt+←`/`Alt+→` move through it, a fresh navigation truncates the forward
steps, and a location that no longer exists is skipped with a status note. It
lives in memory only: it is not written to `settings.json` and is separate
from the bookmarks.

Tests: `internal/ui/focus_test.go`, `nav_test.go`, `viewer_remote_test.go`
(the streamed remote preview) and the phase tests for the focus-mode layout.

## Directory comparison (`internal/dircompare`, `ui/dircompare.go`)

`Compare` walks both local folders without following symlinks and returns the
union of relative paths, each with a left and a right `Side` (a `Snapshot` or
an error) and a `Status`: `left only`, `right only`, `same metadata`,
`metadata differs`, `content differs`, `identical`, `same content, metadata
differs`, `type conflict` or `read error`. `Options.IncludeGitDirectories`
decides whether exact `.git` directories are scanned, and the optional SHA-256
pass fills in `Snapshot.Hash` for matching regular files. A directory or entry
that cannot be read becomes a `ScanError` instead of failing the whole
comparison, so a partial result is still reviewable; cancellation stops it
promptly.

The sync plan is built from the selection and contains copy actions only —
deletions are never generated — and it must be reviewed and approved before
anything runs. Execution re-checks each planned snapshot's filesystem identity
so a path replaced between review and run is refused, and the usual overwrite
and conflict prompts still apply per item.

## Extension points for later phases
- **Archive browsing:** ZIP and TAR-family archives use the virtual read-only
  panel interface (`List`, `InnerOf`/`VirtualPath`, `Display`, `Changed` and
  `OpenEntry`). TAR indexes are streamed with entry/path/decompressed-size
  bounds; entry payloads are read on demand, and selective extraction reuses
  the same validated paths. New codecs should preserve those bounds and the
  no-in-place-editing rule.
- **Storage analysis**: `internal/foldersize` provides the cancellable,
  bounded local scanner described above; the `A` overlay is deliberately
  separate from `fileinfo`, `fsys.HumanSize(int64)`, and panel navigation.
  Future allocation or filesystem-specific enhancements should preserve its
  `uint64` saturating totals, explicit partial states, and fail-closed
  mount-boundary policy.
- **Content search / filters**: `search.Query` is the only matcher. A
  content matcher or a name filter for the panel (`fsys.Options`) can reuse
  `search.ParseQuery`.
- **Preview pane**: `textview` has no UI dependency and could feed a
  one-panel preview.
- **Keys / themes**: `ui.KeyMap` is built from `keybinding.json` and every
  overlay dispatches through it, so a new action only needs a registry entry.
  `theme.Theme` is still a plain struct and `theme.presets` is the only list of
  presets; a user-supplied theme would need a loader in `internal/theme` next
  to it (the scheme/palette split already carries the values a file would
  set).

## Testing

- `foldersize`: nested/empty totals, apparent/allocated top-K retention,
  hard-link path accounting, symlink cycles, duplicate identities, mount
  boundaries, special files and FIFO replacement races, cancellation and
  handle cleanup, partial/error paths, depth/directory/cache bounds, overflow,
  and `uint64` formatting.
- `fsys`: real temp directories (ordering, hidden files, symlinks, permission
  errors, root handling, formatting).
- `panel`: commands are executed synchronously and applied (navigation,
  scrolling maths, stale loads, selection, refresh of deleted directories). The
  render test checks that every line has exactly the panel width across about
  100 sizes, including Unicode and hostile file names.
- `ui`: drives the model with key and resize messages (starts in `$HOME`
  regardless of the working directory, independent panels, Tab, errors, help,
  quit, coalesced key input). The phase-2 tests use an asynchronous harness
  (commands run in goroutines, like the real runtime), because operations
  block on dialog answers. They cover copy/move/delete/rename/edit flows,
  conflicts, cancel, partial-failure reports, typed confirmation, coalesced or
  pasted keys, and that dialogs and help fit 80×24 and smaller screens.
  Folder-size tests cover target selection and panel/selection preservation,
  largest-first and name sorting, drill-down/parent/refresh, help semantics,
  cancellation/dismissal, and visible root failures.
- `ops`: success, nested folders, conflicts (skip / overwrite / apply-all /
  cancel / merge), type mismatch, self-copy and symlinked self-copy, symlink
  loops, unreadable files and folders, special files, disk full, low space,
  cancel mid-file, cross-device move (forced `EXDEV` plus a real one when
  `TWINPANE_XDEV_DIR` is set), verification failure, source-removal failure,
  delete safeguards, symlinks never followed, partial delete, the managed
  trash store (index round-trip, unavailable/failed moves, restore,
  cross-filesystem restore, `Sweep` by age and by cap, `Empty`), trash
  failure never falling back to permanent delete, and name validation.
- `scripts/tui_smoke.sh` (phase 1, plus `h`/sort checks) and
  `scripts/tui_smoke_ops.sh` (phase 2): run the compiled binary in tmux and
  assert on the captured screen and on the filesystem.
- Phase 3 unit tests:
  - `editor/process_linux_test.go` runs a helper "editor" on a **real pty**
    under a shell-like parent in its own foreground group. It checks that a
    self-suspending editor doesn't stop TwinPane and is resumed, plus exit
    status, signal, start failure, terminal-mode reset, input flush and the
    no-terminal case.
  - `search_test.go`: matching rules, hidden files, symlink loops, unreadable
    folders, truncation/batching, cancel.
  - `batchrename_test.go`: validation, ordering, swaps and cycles, case-only
    renames, never-overwrite, partial failure blocking dependents, restoring
    and reporting temporary names, cancel, name transforms.
  - `ui/phase3_test.go`: typeahead after `e`, editor exit messages, targeting
    for edit/rename, sort/reverse/hidden with cursor identity, unknown metadata
    ordering, search jump/cancel/unreadable, bulk rename (pattern, swap by row
    edits, validation and cancel, external editor, partial-failure report),
    help/footer.
- `scripts/ptyterm.py` is a raw-pty terminal emulator (pyte). It answers the
  queries a real terminal answers (DA1, OSC 11, XTGETTCAP, DECRQM, CPR …),
  optionally after a delay, and runs interactive bash with job control, so a
  stopped or crashed TUI shows the shell prompt exactly as a user would see
  it. On top of it:
  - `scripts/editor_check.sh` drives real Neovim: normal edit, `Ctrl+Z` in the
    editor, `:cq`, `kill -9`, typeahead `e:wq`, double `e`.
  - `scripts/feature_check.sh` drives search (jump, progress, cancel, result
    cap, no match), bulk rename (pattern, swap, conflicts and cancel) and
    targeting, and checks the filesystem afterwards. v0.3.1: the live box
    (jump, progress, `Esc` while indexing leaves no `find`/`fd` process,
    broad query, no match, edit from the box with `$EDITOR` unset).
- v0.3.1 unit tests:
  - `proc/proc_test.go`: lookup rules, start/wait/exit codes/signals, fd
    mapping, `Kill` during `Wait` (race detector).
  - `proc/guard_test.go`: no seccomp-unsafe process API in non-Windows code.
  - `search/index_test.go`: fd/find/walker give the same entries
    (hidden, symlinked root, unreadable folders), tool-failure fallback, cap,
    a canceled index returns promptly, ranking. That the tool process itself
    is killed is covered by `TestKillDuringWait` and by `feature_check.sh`
    (no `find`/`fd` left after `Esc`).
  - `editor`: `Resolve`/`Detect` (missing `$EDITOR` fallback, duplicates,
    GUI filtering).
  - `ui/feedback_test.go`: gray selection without ✓/yellow, mirrored
    selection, chooser, multi-file edit, live box behaviour.
- `scripts/android_check.sh`: see above.
- Phase 4 tests:
  - `scrollbar_test.go`: no thumb when it fits, proportional size,
    end positions and monotonic movement, tiny tracks, `OffsetAt`.
  - `panel/phase4_test.go`: thumb on the border, hidden when it fits,
    `ScrollBy` keeps the cursor visible, `HitTest`, `SetShowHidden` keeps
    entry and screen row.
  - `editor/hint_test.go`: every family, generic text for unknown editors
    (no Neovim keys), symlinked editors, Windows paths.
  - `ui/phase4_test.go` (controllable clock, 100×24, 30 extra files):
    indicators per panel and after scroll/sort/hidden/resize/refresh, search
    indicator, hint bar per context and width, help vs key map, tap, double
    tap exactly once, wheel under the pointer, scrollbar click/drag, right
    click, dialog tap safety (guard, press/release mismatch, outside taps),
    hint-bar taps, chooser taps, mouse ignored while editing, mouse mode back
    after the editor, search/bulk by touch, hidden toggle in both panels and
    in search, bulk commit guidance at every width, the editor card (Neovim,
    others, unknown, auto-launch, Esc, re-arm), saved detection.
  - `scripts/phase4_check.sh`: the real binary on a raw pty, with Termux's
    byte sequences (ptyterm steps `click:TEXT`, `dclick:TEXT`,
    `wheel:N:TEXT`, `clickat:X,Y`, `mode:N`/`nomode:N`). It checks the mouse
    modes, tap/double tap/swipe, the scrollbar track, hint-bar and help taps,
    the `H` toggle, the dialog `No`/`Yes` taps with filesystem checks, the
    editor card with real Neovim (save, mouse modes restored, double-tap
    edit, "nothing saved" hint, card re-armed, Esc), bulk guidance plus a
    `Rename (y)` tap, and `--no-mouse`/`TWINPANE_NO_MOUSE`.
- Phase 6 tests:
  - `compress`:
    - The format table, `MatchExt`/`CheckName`, wrong extensions and unknown
      formats.
    - Detection with a fake `lookPath`: missing tools, the Termux reason, and
      selection checks.
    - Every TAR codec and single-file format round-tripped, levels, several
      sources keeping their structure, and the output excluded from itself.
    - Special files reported, non-Latin-1 gzip names, overwrite refusal,
      cancel cleanup, an unwritable destination, and unreadable files left
      out.
    - 7-Zip: banner parsing, argument building and warnings. A fake `7z`
      script covers arguments (names such as `-rf` and `@list`), exclusions,
      failure, no output, warnings, and cancel (the process group is
      killed). `TestReal7z` runs the installed 7-Zip when present.
  - `bookmarks`: config location order; add, list, rename and remove
    persisted; duplicates; a corrupt file never overwritten; bad entries
    skipped; concurrent instances merged; path states; name cleaning; an
    unwritable config folder.
  - `opener`: `ByName`, `Sniff` (24 cases), file detection, platform
    detection, argv keeping awkward names intact, choices per type and
    platform (at most 9), `Prefers`, and `Launch` (arguments unchanged,
    failure reported, a long-running program detached, a relative path
    refused).
  - `storage`: mountinfo parsing, mount lookup, size math, filesystem type
    and read-only flag, a real `Stat` of the test folder, unavailable values.
  - `ui/newfile_test.go`: the New menu (entries, hints, F7), New folder
    through the menu, file creation without a format, with a preset, with a
    custom extension, full names (`notes.md`), replaced extensions, format
    search by category/description/no match, conflicts, invalid names, empty
    name with a format, missing folder, permission denied, pasted text, mouse
    (menu rows and the ◂ arrow), archive refusal, action-menu entries, and a
    44×18 terminal.
  - `history`: retention defaults and limits, record/reload round trips,
    newest-first ordering, pruning (never the running session), statuses
    (failure, cancel, interrupted), damaged/newer/hand-edited files, concurrent
    writes, two stores on one file, permissions, size bounds, `Update` while
    running.
  - `ui/history_test.go`: background recording (copy, move, delete), failures,
    cancellations and interruptions, foreground rename/new file/new folder,
    archive and permission records, rclone exit codes, persistence across
    restarts, retention from settings and the `+`/`-` keys, the merged Tasks
    list (this run plus earlier runs, headings and order, one cursor over live
    and recorded rows, read-only records, `x` never touching earlier runs,
    clicks selecting a historical row), a 40×12 and a narrow terminal,
    damaged and newer files, and that progress updates create no records.
  - `ui/phase6_test.go`: the compress dialog (selectors, extension swap,
    remembered format, structure, single-file refusal, wrong extension,
    unavailable 7Z, overwrite confirmation, awkward names, cancel leaves
    nothing), bookmarks (add, duplicate, jump, rename, remove, empty list
    keys, missing folder not redirected, refused in archives, corrupt file),
    open (Termux argv with a hostile name, failure report, no opener, Open
    with list and Share, refused for folders and archives, Run a program
    without a shell), the menu (entries, Delete last/danger, letters, Copy
    and Delete confirmations, Share, bookmark toggle, archive and folder
    context, chip and title taps), storage (values and bar, unavailable),
    help and hint placement.
  - `scripts/phase6_check.sh`: the real binary on a raw pty: TAR.GZ with the
    level selector, 7Z via the installed 7-Zip, 7Z unavailable (desktop and
    Termux wording), GZIP of one file, bookmarks, the menu by key and title
    tap, Open/Share through a recording stand-in `termux-open` (argv checked
    byte for byte, no shell expansion), no-opener messages, Run a program,
    storage, and the default ZIP.
  - `ui/phase7_test.go`: the editor confirmation (double tap on Markdown and
    .txt with Neovim, nano and a mock `mdhandler`, tips on and off: card
    shown, nothing launched, the taps schedule no command at all
    (`runPending` fails on any timer), 30 s of fake-clock idle time plus a
    resize, swipes, a stray release, unrelated keys and pasted newlines change
    nothing, Open launches exactly once with that file; Cancel, Esc, Enter,
    Tab+Enter; the second tap's release landing on Open, a too-early third
    tap, press-on-Open/release-elsewhere, stale and replaced cards; `e`
    unchanged; binary warning unchanged). The help screen: frame intact and
    unmoved at the top, middle and end at 4 sizes, thumb, position, wheel;
    7 sizes down to 30×7 and resizes while filtering; nothing drawn outside
    the box; the filter (case, key names, several words, no match, paste,
    Enter/Esc/Backspace, the full help restored exactly, the data unchanged);
    filter + scroll + Esc; touch (hint, border tap, wheel, tap closes); keys
    before the first render.
  - `scripts/phase7_check.sh`: the real binary on a raw pty: Markdown with a
    real Neovim (11 s idle, swipes and keys, Esc, then Open), .txt (Cancel,
    Enter), a mock handler named `md-handler` (not run while waiting, run
    once on Open), the binary warning, the help frame while scrolling, the
    filter, and 30×7 / 30×10 terminals.

## Activity log (`internal/activity`, `internal/ui/activity.go`, `internal/ui/activityview.go`)

Two records, two purposes. `internal/history` is the *operation* record: what
happened to files, browsable in the Tasks screen, written atomically per
operation. `internal/activity` is the *action* record: what the program was
doing, for troubleshooting, written as an append-only NDJSON line per action.

Three properties make it cheap enough to leave on:

- **One file, appends only.** Each entry is one `write` to an `O_APPEND` file,
  so a line is never interleaved with another instance's line and a crash loses
  at most the entry in flight. No `fsync`: this is diagnostics, not a record of
  truth. Rotation at a configurable size (three older files) plus an age limit
  keeps the footprint bounded; malformed lines are skipped and counted.
- **Central hooks, not per-call sites.** Every external program goes through
  `proc.Start`, so `proc.SetTrace` reports all of them (`internal/proc/trace.go`).
  Warnings and errors land in `App.setStatusLevel`. Dialogs, screens and
  overlays are detected by diffing `App.dialog` and a screen name in `Update`
  instead of at the ~100 places that assign them. Navigation is noticed where a
  panel applies a load. Tasks, operations, cloud calls and settings changes each
  have one funnel. Nothing per progress tick, per cursor move or per frame.
- **Redaction in the sink.** `activity.Store.Log` runs `Redact` on every field
  before encoding, so a call site cannot write a credential by accident; the
  redactor covers passwords, tokens, keys, URL userinfo, `Authorization`
  headers and secret flags, in messages, error text and command arguments.
  Text-field contents, search queries, the clipboard and the environment are
  never passed to it in the first place.

The viewer (`L`) is a full-body screen following the Tasks screen's pattern:
one snapshot of the log, a category filter (`activity.CatFilter`, including a
"Warnings & Errors" filter that cuts across categories), a minimum-level filter
and a typed query. Filters never change what is stored.

## Hot paths (render, sort, search, comparison)

An audit of the program found four places where ordinary use paid more than it
had to; the fixes are small and local, and none changes a result:

- **Panel render.** `Panel.SelectionStats` counts the listed entries, the
  selected ones and their size in one pass and caches the result against
  `(entryGen, sel.gen)`. `entryGen` moves when `Apply` replaces the listing;
  the selection carries its own generation in a package-wide counter, so a
  shared selection changed through the other panel invalidates both caches and
  a fresh selection can never collide with an old number. `realCount`,
  `summaryText` and the hint bar read the cache (`SelectionCount`,
  `TargetCount`, `TargetsAllFiles`) instead of calling `Selection()` and
  `Targets()`, which allocate.
- **Sorting.** `fsys.SortEntries` precomputes the lower-cased name (and, for
  sort-by-type, the extension) once per entry and sorts an array of
  `sortItem`s, so the comparator no longer lower-cases two names per compare.
- **Ranking.** `search.Rank` scores each match once and sorts the scored
  slice; the old comparator called `Query.Score` twice per comparison.
- **Directory comparison.** `dircompare` indexes scan errors by folder and
  walks each entry's ancestors to find the nearest one, instead of testing
  every error against every entry.
- **Process pipes.** `archive.exec7z` and `compress.runCapture` release their
  reader goroutines after a two-second grace period once the child has exited:
  a helper that inherited the pipe can hold it open, and waiting for EOF
  without a limit hung a finished extraction.

## Trash screen (`internal/ui/trashview.go`)

The screen is a full-body overlay like the Tasks screen, held in
`uiState.trash`, and `T` opens it while `t` still opens the tasks — the two
are separate sections in `keybinding.json` (`trash.*` and `task.*`), so a
rebind of one cannot disturb the other. It shows one line per item
(`name`, the origin path, then `age · size` right-aligned) and an empty state
when there is nothing to undo.

- **One action at a time, off the input loop.** Restore, delete-for-good and
  empty return a `tea.Cmd` (`trashRestoredMsg`, `trashRemovedMsg`,
  `trashEmptiedMsg`) instead of calling the store in the key handler, because a
  cross-filesystem restore copies a tree and emptying walks every item.
  `beginTrashWork`/`endTrashWork` hold a single flag: the row and the screen
  header name the running action, and a second request reports "still working"
  rather than starting a parallel one. `trashBusy` also trims the hint bar to
  the close key. There is no cancel: `TrashStore.Restore`/`Empty` take no
  context.
- **Sweeps do not stack.** `trashSweeping` is set when a sweep command is
  returned and cleared in `trashSwept`, so an overdue sweep is not started
  again by every key press that arrives while a slow one runs; a request that
  arrives meanwhile is dropped and the next sweep uses the new retention.
- **Restore** asks `trashRestoreTarget` for a destination: the recorded origin
  when its folder still exists and the name is free, otherwise the other panel
  (then the active one, then home) with `freeNameIn` numbering the clash
  (`report.txt` → `report (2).txt`). `TrashStore.Restore` re-checks that the
  destination does not exist, so the UI choice and the store cannot disagree.
  Both panels refresh afterwards.
- **Delete for good** and **empty the trash** reuse the standard dialogs and
  the same "result is a notification" rule; `Empty` counts what it freed.
- **Retention** comes from `settings.Trash.Days` (default 29). No timer is
  started: `Init` sweeps once, and `trashMaybeSweep` runs another sweep from
  `Update` when six hours have passed, so a long session still prunes and no
  Tea command outlives the screen. A sweep that removed nothing is silent; one
  that removed something reports the count as a single notification.
- The cached count and size (`refreshTrashStats`) feed the Settings row
  *In the trash now*; deleting, restoring and sweeping refresh it.

### Keeping the store out of the way

The trash is a folder in the user's data directory, so it can be reached by the
file manager that is meant to be the only thing deleting into it. Three small
pieces stop that from being a way to lose it:

- `trashHiddenPaths` (the store's folder, plus the `twinpane` folder around it
  when it is named that) is applied by `hiddenLister`, a `fsys.Lister` wrapper
  the panels start with. Nothing in `internal/panel` knows about the trash, and
  a place that brings its own lister (a remote, an archive) is unaffected. The
  hidden entries are counted in `Listing.Hidden`, the same way the hidden-file
  switch treats its own.
- `App.leaveHidden` runs when a finished load names one of those folders — a
  startup folder, Go to, a bookmark, a pasted path — and sends the panel to the
  closest visible folder above with a note that `T` is the way in.
- `TrashStore.Contains` is checked by `PlanDelete`/`Delete` through
  `checkNotTrash`, so a deletion of the trash (by any route, including an API
  user) is refused with a message that names the screen. The start-up sweep
  only ever looks inside its own index, so it cannot remove the store either.

The folder can still disappear from outside, and the store is built for that:
`prepare` creates both sub-folders whenever they are missing, so a deletion
after the fact simply works and the trash is rebuilt. `Recreated` records that
it happened, and `App.takeTrashRecreated` reports it once — at start-up with
the other load notices, or from a sweep when the folder vanished while TwinPane
was open. A marker file one level above the store (`.twinpane-trash`) is what
tells a first start from a folder that was deleted: an empty trash is normal on
day one and news on day two.

`repair` reconciles the two folders on every sweep and on every empty: an item
without a record cannot be listed or restored, so keeping it would only hold
space, and a record without an item describes nothing. Both are dropped, and
`TrashSweep.Orphans`/`Lost` carry the counts so a sweep can mention them.

The search follows the same rule: `search.IndexOptions.Skip` and
`search.ContentOptions.Skip` prune the folders in the walker, and the indexer
filters external-tool output (`fd`, `find`) through the same `SkipPath`, so a
trashed file is never offered as a search result that leads back to the store.

## Long jobs in a worker process (`internal/jobs`)

A compression (`z`) and a video conversion (`V`) are the two operations that
can run for many minutes and never need to ask anything: both take their
answers up front (sources, destination, quality) and report failures as
results. That makes them detachable — and only them. A copy, move or delete
can still raise `ops.Hooks.Conflict` or `LowSpace` in the middle of the work,
and a question needs a screen, so those stay goroutines of the interface and
`Q` still refuses while one runs.

### The worker

`jobs.Launch(dir, spec)` writes the job's state file and starts a second
TwinPane process with `--run-job STATE` (`jobs.RunState`). The child is
started through `proc.Start` — the same seccomp-safe path every other child
takes (`TestNoSeccompUnsafeProcessCalls` forbids `os/exec` outright) — with:

- its own session (`Setsid` on Unix; a new process group and no console on
  Windows), so a `Ctrl+C`, a hangup or the interface exiting cannot reach it;
- `stdin`/`stdout`/`stderr` on `/dev/null`, so it can never write into the
  screen the interface owns;
- an environment without `TERM`/`TMUX`/… , so nothing in the engine believes
  there is a terminal to talk to;
- its own working directory (the jobs folder), since every path in a `Spec`
  is absolute.

The interface reaps the child in a goroutine and forgets it: the worker's
lifetime is its own. `RunState` runs `video.Run` or `compress.Create` with
`ops.Hooks{Progress: …}` only — no `Conflict`, no `LowSpace` — which is why a
detached job uses the safe defaults the interface would use when it cannot ask
either: an existing destination is skipped, a low disk aborts.

### The state file

One JSON file per job, `<config>/jobs/job-<UTC stamp>.json`
(`bookmarks.ConfigDir`), versioned (`formatVersion`) so a newer TwinPane's
file is never overwritten by an older one (`Prune` and `Load` keep files whose
version is ahead). It holds the `Spec` (what to run), `PID`, `Started`/
`Updated`, the live `ops.Progress`, and — once the job ends — the `Outcome`
(status, summary, output, counts, per-item errors, cleanup failure, `Finished`).

`Save` writes a temporary file in the same folder, `Sync`s it and renames it
over the old one, so a reader never sees a half-written file; `saveMu`
serialises writers inside one process. The worker rewrites it at most every
`ProgressInterval` (250 ms), which keeps a fast engine from turning progress
into a disk-bound job.

### Stopping a job

`jobs.Cancel(statePath)` writes `<state>.cancel`. That is a file rather than a
signal on purpose: it works on every platform, does not depend on the remembered
PID still being right (PIDs are recycled), and asks for the job's *safe* point
instead of killing it. The worker polls it every 250 ms — and once before it
even starts, so a request made between launch and first tick is not lost. The
request is spent with the job: `finish` and `Remove` delete it, so a leftover
cannot strike a later job. The engine then does what it does for any
cancellation: the temporary file is removed, nothing is published, and the
`Outcome` says `canceled`.

### The interface side (`internal/ui/jobworker.go`)

- **Starting.** `startDetached` mirrors the old path — `newSession`,
  `historyBegin`, the `compressJobs`/`videoJobs` entry the window draws from —
  and then hands the work over instead of starting a goroutine. A session for
  a worker job deliberately gets **no** `s.listen()`: nothing ever posts to its
  channel, so waiting on one would leak a goroutine per job.
- **Following.** `pollJobs` schedules one `jobPollMsg` every 200 ms while any
  followed task is active (`pollScheduled` keeps a single tick pending; an
  idle interface schedules none). `handleJobPoll` loads each state file and
  `applyDetachedProgress` copies it into the task and the job state the window
  draws — the same fields `opProgressMsg` filled for an in-process job, so a
  detached job's bar, window and task row are indistinguishable from a local
  one.
- **Finishing.** A state with an `Outcome` goes through `finishZip` /
  `finishVideo` after `compressResultOf` / `videoResultOf` rebuild the engine's
  result type from it — the same code an in-process job takes, so the summary,
  the notification, the task state and the history record are produced by one
  path rather than two.
- **Adopting** (`Init` → `adoptJobs`, before the first frame): finished →
  `history.Add` with the outcome's real status plus a notification, and the
  file is removed; running → a normal task of this run with the worker's
  progress, a live bar and a working cancel (`newSession`'s context is
  cancelled immediately — the job belongs to the worker, not to this process);
  stale (`Updated` older than `StaleAfter`, 3 min) → recorded as
  `history.StatusInterrupted` with an explanation and removed. Then
  `jobs.Prune` keeps the newest `MaxKeep` finished files. `history.load()`
  would mark any `running` record `Interrupted` on the next start, which is
  exactly why a handed-over job's record is *dropped* rather than left running
  (see below) and why adoption writes an explicit final status.
- **Cancelling.** `cancelTask` routes a worker job to `cancelDetached`, which
  writes the request and marks the task `STOPPING` until the outcome arrives;
  the task list, the window and `^C` all reach it through the same call.
- **Quitting.** `Update`'s tail runs for every message — including the `Q`
  handler, which returns to `update` first — so `releaseDetachedJobs` runs
  exactly once: each running worker job's history record is `Drop`ped (the
  *next* start records the real outcome; a record left `running` would only be
  re-marked `interrupted`) and the activity log says what was left behind.
  `Q` itself quits while the active task is a worker job, with a status note
  issued *before* `quitting` is set, because `notify` drops messages once it
  is.

Two smaller pieces belong to the same story: `history.Store.Drop` (remove a
record this run must not own) and `history.Update.Started` (an adopted job
began before this run, so its record's start time is corrected). And in
`cmd/twinpane/main.go`, `signal.Notify(os.Interrupt)` keeps a `Ctrl+C` that
arrives while an editor or the viewer holds the terminal from killing the
interface behind Bubble Tea's back — the terminal would be left in raw mode;
the signal now only ever stops the program that has the terminal.

### Tests

- `internal/jobs`: state round-trip, `LoadDir` newest-first with damaged files
  apart, cancel file lifecycle, `Live`/stale, `Spec.Valid`, `Prune` (running
  and newer-version files survive), `RunState` end-to-end with the real TAR
  engine, `RunState` cancelling against a stubbed engine (so the test measures
  the contract, not gzip's speed), and `Launch` against a stand-in worker
  script — `executable` is a variable for exactly that.
- `internal/ui/jobworker_test.go`: the interface's half, with
  `App.jobsLaunch` swapped for a stand-in that writes the state file and lets
  the test play the worker: a finished result reaching window/history/task
  list, quitting leaving the job running with no bogus record, `c` writing the
  request and the cancellation being reported, adoption of a finished/running/
  lost triple, and the same for a video conversion.

## The quit question (`internal/ui/quit.go`)

Nothing closes over a task. Every path that can end the program goes through
`App.requestQuit` — `Q`/`F10` from the panels (`k.Quit`), and `Ctrl+C` where it
means leave (the viewer, properties, search, bulk rename, advanced search,
each of which used to set `quitting` and return `tea.Quit` directly). With
`!busy()` it quits at once: there is nothing to warn about. With work running
it opens `dlgQuit`, a button dialog built like `jobStartDialog`.

**The three answers.** `Leave it running (l)` is offered only when
`canOutlive(active)` — every active task is in `App.detached`, i.e. runs in a
worker process. A copy, move or delete can still raise `Conflict`/`LowSpace`,
which needs this screen, so it is never offered as something that can be left
behind; there the dialog offers `Stop it and leave (s)` and `Stay (Esc)` only.
Focus starts on *Leave* when the work can be left, on *Stay* when it cannot
(so `Enter` never stops work by accident), and on *Quit* once nothing runs any
more. `Esc` is `onEsc` → `quitStay`, which also clears a pending stop.

**Stopping first.** `quitStopAndLeave` calls `cancelTask` for every active
task (the worker job's `.cancel` request, an in-process engine's context, a
prompt's queued decision — `removePrompts` drops it and `hooks`' blocked
`Conflict`/`LowSpace` reply unblocks on `ctx.Done`), then sets
`App.quitAfterStop` instead of quitting. `Update`'s tail turns that into the
exit: `quitAfterStop && !busy()` → `quitting` + `tea.Quit`, so TwinPane waits
for the last task to reach a safe point rather than abandoning it. A task
whose cancel is refused (owned by a prompt this dialog cannot see) keeps the
dialog open and says so, rather than waiting for a stop that was never
requested. Input stays live while the stop is in progress (the status row says
*Stopping N tasks before leaving…* and `t` still shows them), and the exit
waits for every task running by then — a task started during the wait joins
it instead of being closed over.

**The question follows the work.** `fillQuitDialog` rebuilds title, body and
buttons from the tasks that are running *now*, and `refreshQuitDialog` runs
from `Update`'s tail on every message: a task that finished while the dialog
was open disappears from it, and the button set is recomputed. The focus
survives only when the button set is unchanged — a label match across a
changed set could otherwise move focus from *Stay* onto *Stop it and leave*.
Prompts queue behind the dialog (`showNextTaskPrompt` refuses while one is
open), so the question is never silently replaced by a task's own question.

**`Ctrl+C` is unchanged.** The panels-level `browse.interrupt` block in
`update` runs before the overlay key handlers, so while anything runs `^C`
still cancels the latest task and never exits; it reaches `requestQuit` only
when idle, which is exactly when there is nothing to ask about. That ordering
is what makes "the dialog appears only when the program is actually about to
exit" true for every key.

Tests: `internal/ui/quit_test.go` — staying, stopping-then-leaving (the
worker's cancellation arriving before the exit), the in-process task that is
never offered as leavable, `^C` interrupting instead of quitting, the dialog
following the tasks to "nothing is running any more", and quitting without a
question when nothing runs; plus the updated `TestBackgroundTasksKeepUIResponsiveAndCancelSelectedTask`
(`q` asks rather than opening the task view) and `TestQuittingLeavesADetachedJobRunning`
(the three answers, and `l` leaving the job running).
