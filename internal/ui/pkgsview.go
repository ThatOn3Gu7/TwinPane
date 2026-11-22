package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ThatOn3Gu7/TwinPane/internal/fsys"
	"github.com/ThatOn3Gu7/TwinPane/internal/panel"
	"github.com/ThatOn3Gu7/TwinPane/internal/pkgs"
	"github.com/ThatOn3Gu7/TwinPane/internal/scrollbar"
)

// The Packages screen (`I`).
//
// It is the one place where TwinPane changes the machine rather than the
// files in it, so the rules are stricter than anywhere else:
//
//   - Nothing runs until the plan is on screen. Every action is first a list
//     of exact command lines, with the elevation program at the front, and
//     the confirmation is that list — not a one-line "Install htop?".
//   - The plan is what runs: the executor walks the very commands that were
//     shown, in order, and stops at the first failure.
//   - The screen never writes to a system directory itself. It runs the
//     system's package manager, in the terminal TwinPane already has, with
//     DEBIAN_FRONTEND=noninteractive and no progress bars, so a password
//     prompt or a question lands in the task's output where it can be read.
//   - A package file that does not match the system is refused, not handed to
//     a program that would fail confusingly.
//
// The screen has two tabs: installed packages (a filterable list, with
// remove) and the repositories (a query to search, and to install by name).
// Letters act on the list on both tabs and `u` puts the cursor in the field,
// so a package name can contain any letter and no action key is swallowed by
// a field that is always listening. A package file on the cursor is installed
// with `I` straight from the panels, without opening the screen at all.

// pkgsTab is which half of the screen is shown.
type pkgsTab int

const (
	tabInstalled pkgsTab = iota
	tabRepos
)

// pkgsView is the screen's state.
type pkgsView struct {
	sys    pkgs.System
	tab    pkgsTab
	loaded bool
	list   []pkgs.Package
	filter []pkgs.Package // the list after the query
	query  string
	// editing is set while the filter field on the Installed tab has the
	// keyboard: letters type into it instead of running their action. The
	// Repositories tab is always editing (its query is the point of it).
	editing bool
	sel     int
	offset  int
	err     error
	loading bool
	// output is the transcript of the last action, shown under the list.
	output string
	// busy is set while an action started from this screen runs. The screen
	// stays readable, and a second action is refused by pkgConfirm ("one at a
	// time") rather than queued; leaving the screen with Esc does not cancel
	// the task, which is why busy only gates the confirmation.
	busy  bool
	runID int
}

// detectPackages asks the machine what its package manager is. The test
// harness replaces the answer so a distribution can be simulated exactly.
func (a *App) detectPackages() pkgs.System {
	if a.pkgDetect != nil {
		return a.pkgDetect()
	}
	return pkgs.Detect(pkgs.Env{GOOS: a.goos, Getenv: a.getenv, LookPath: a.lookPath})
}

// openPackages opens the screen (I).
func (a *App) openPackages() tea.Cmd {
	sys := a.detectPackages()
	if !sys.Available() {
		why := sys.Why
		if why == "" {
			why = "this system has no package manager TwinPane knows"
		}
		a.noteStatus(lvlErr, "packages are not available here: "+why)
		return nil
	}
	a.pkgScr = &pkgsView{sys: sys}
	return a.loadPackagesCmd()
}

// closePackages leaves the screen. A running action is a background task like
// every other one, so leaving does not stop it: the task list keeps it, with
// its output, until it finishes.
func (a *App) closePackages() tea.Cmd {
	if a.pkgScr != nil && a.pkgScr.busy {
		a.noteStatus(lvlInfo, "leaving the screen — the action keeps running, in the task list (t)")
	}
	a.pkgScr = nil
	return nil
}

// pkgsLoadedMsg carries the installed list.
type pkgsLoadedMsg struct {
	list []pkgs.Package
	err  error
}

// loadPackagesCmd reads the installed packages off the UI loop.
func (a *App) loadPackagesCmd() tea.Cmd {
	v := a.pkgScr
	if v == nil {
		return nil
	}
	v.loading = true
	sys := v.sys
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		list, err := pkgs.Installed(ctx, sys)
		return pkgsLoadedMsg{list: list, err: err}
	}
}

// applyLoaded fills the list and rebuilds the filtered view.
func (v *pkgsView) applyLoaded(msg pkgsLoadedMsg) {
	v.loading = false
	v.loaded = true
	v.err = msg.err
	v.list = msg.list
	v.refilter()
}

// refilter applies the query to the list, keeping the order the manager gave
// (which is alphabetical on every one of them).
func (v *pkgsView) refilter() {
	q := strings.ToLower(strings.TrimSpace(v.query))
	if q == "" {
		v.filter = v.list
	} else {
		v.filter = v.filter[:0:0]
		for _, p := range v.list {
			if strings.Contains(strings.ToLower(p.Name), q) {
				v.filter = append(v.filter, p)
			}
		}
	}
	if v.sel >= len(v.filter) {
		v.sel = max(0, len(v.filter)-1)
	}
}

// current is the selected package.
func (v *pkgsView) current() (pkgs.Package, bool) {
	if v.sel < 0 || v.sel >= len(v.filter) {
		return pkgs.Package{}, false
	}
	return v.filter[v.sel], true
}

// pkgKey routes keys on the Packages screen.
//
// The rule for letters on this screen is the same on both halves: they act on
// the list, and `u` puts the cursor in the field when a name has to be typed.
// Without that, a filter field that is always listening would swallow `d`
// (remove) and `r` (reload), and an action key that is always listening would
// make a package called "install" impossible to type.
func (a *App) pkgKey(msg tea.KeyMsg) tea.Cmd {
	v := a.pkgScr
	if v == nil {
		return nil
	}
	switch {
	case a.is("packages.close", msg):
		if v.editing {
			v.editing = false
			return nil
		}
		return a.closePackages()
	case a.is("packages.tab", msg):
		v.editing = false
		if v.tab == tabRepos {
			v.tab, v.query = tabInstalled, ""
			v.refilter()
		} else {
			// The Repositories tab is where a name is typed, so it arrives
			// with the field ready: Esc gives the keyboard back to the list
			// keys, and u takes it again.
			v.tab, v.query, v.editing = tabRepos, "", true
		}
		return nil
	case a.is("packages.help", msg):
		a.openHelp()
		return nil
	}
	if v.editing {
		return a.pkgEditKey(msg)
	}
	page := max(1, a.pkgRows())
	switch {
	case a.is("packages.up", msg):
		v.sel--
	case a.is("packages.down", msg):
		v.sel++
	case a.is("packages.pageUp", msg):
		v.sel -= page
	case a.is("packages.pageDown", msg):
		v.sel += page
	case a.is("packages.first", msg):
		v.sel = 0
	case a.is("packages.last", msg):
		v.sel = len(v.filter) - 1
	case a.is("packages.filter", msg):
		v.editing = true
		return nil
	case a.is("packages.remove", msg):
		return a.pkgRemoveConfirm()
	case a.is("packages.refresh", msg):
		if v.tab == tabRepos {
			return a.pkgSearch()
		}
		return a.loadPackagesCmd()
	case a.is("packages.query", msg):
		if v.tab == tabRepos {
			return a.pkgSearch()
		}
		v.editing = true
		return nil
	case a.is("packages.install", msg):
		if v.tab != tabRepos {
			a.noteStatus(lvlInfo, "installing by name happens on the Repositories tab — Tab switches to it")
			return nil
		}
		return a.pkgInstallByName()
	case a.is("packages.update", msg):
		return a.pkgConfirm(pkgs.PlanUpdate(v.sys), "Refresh the package lists")
	case a.is("packages.upgrade", msg):
		return a.pkgConfirm(pkgs.PlanUpgrade(v.sys), "Upgrade the installed packages")
	default:
		return nil
	}
	if v.sel < 0 {
		v.sel = 0
	}
	if v.sel >= len(v.filter) {
		v.sel = max(0, len(v.filter)-1)
	}
	a.pkgScrollIntoView()
	return nil
}

// pkgEditKey is the keyboard while a field has it: text goes in, Enter runs
// what the tab does with the text, Esc gives the keyboard back.
func (a *App) pkgEditKey(msg tea.KeyMsg) tea.Cmd {
	v := a.pkgScr
	switch {
	case a.is("dialog.confirm", msg):
		v.editing = false
		if v.tab == tabRepos {
			return a.pkgSearch()
		}
		return nil
	case msg.Type == tea.KeyCtrlU:
		v.query = ""
	case msg.Type == tea.KeyBackspace:
		if n := len(v.query); n > 0 {
			v.query = v.query[:n-1]
		}
	case msg.Type == tea.KeySpace:
		v.query += " "
	case msg.Type == tea.KeyRunes:
		v.query += string(msg.Runes)
	default:
		return nil
	}
	if v.tab == tabInstalled {
		v.refilter()
	}
	return nil
}

// pkgRows is how many list rows fit.
func (a *App) pkgRows() int {
	if a.height <= 0 {
		return 0
	}
	// title + status + hints rows are the chrome; the screen adds a tab row,
	// a blank, the filter field, the column header and room for the last
	// action's transcript, so the row count does not change while it fills.
	return max(1, a.height-14)
}

func (a *App) pkgScrollIntoView() {
	v := a.pkgScr
	if v == nil {
		return
	}
	rows := a.pkgRows()
	if v.sel < v.offset {
		v.offset = v.sel
	}
	if v.sel >= v.offset+rows {
		v.offset = v.sel - rows + 1
	}
	if v.offset < 0 {
		v.offset = 0
	}
}

// pkgSearch plans and runs a repository search.
func (a *App) pkgSearch() tea.Cmd {
	v := a.pkgScr
	if v == nil {
		return nil
	}
	term := strings.TrimSpace(v.query)
	if term == "" {
		a.noteStatus(lvlErr, "type what to look for first, then Enter")
		return nil
	}
	plan := pkgs.PlanSearch(v.sys, term)
	if plan.Empty() {
		a.noteStatus(lvlErr, "this system's package manager cannot search from here")
		return nil
	}
	return a.pkgConfirm(plan, "Search the repositories for "+term)
}

// pkgInstallByName plans installing what was typed on the Repositories tab as
// a package name. The name is checked before a command is built, so a typo is
// a refusal here rather than an argument to apt.
func (a *App) pkgInstallByName() tea.Cmd {
	v := a.pkgScr
	if v == nil {
		return nil
	}
	names := pkgs.SplitNames(v.query)
	if len(names) == 0 {
		a.noteStatus(lvlErr, "type a package name on the Repositories tab first, then i")
		return nil
	}
	plan := pkgs.PlanInstall(v.sys, names)
	if plan.Empty() {
		a.noteStatus(lvlErr, "cannot install that by name: "+strings.Join(names, " ")+" is not a package name this system accepts")
		return nil
	}
	return a.pkgConfirm(plan, "Install "+strings.Join(names, " "))
}

// pkgRemoveConfirm plans removing the selected package.
func (a *App) pkgRemoveConfirm() tea.Cmd {
	v := a.pkgScr
	if v == nil {
		return nil
	}
	p, ok := v.current()
	if !ok {
		a.noteStatus(lvlErr, "nothing is selected to remove")
		return nil
	}
	if v.sys.Manager == pkgs.MSI {
		a.noteStatus(lvlWarn, pkgs.MSIUninstallHint)
		return nil
	}
	plan := pkgs.PlanRemove(v.sys, []string{p.Name})
	if plan.Empty() {
		a.noteStatus(lvlErr, "this system's package manager cannot remove packages from here")
		return nil
	}
	return a.pkgConfirm(plan, "Remove "+p.Name)
}

// pkgConfirm shows the plan — every command, in full — and asks. The dialog is
// the confirmation: there is no separate "are you sure" after it.
func (a *App) pkgConfirm(plan pkgs.Plan, title string) tea.Cmd {
	if plan.Empty() {
		a.noteStatus(lvlErr, "nothing to run: this system has no command for that")
		return nil
	}
	v := a.pkgScr
	if v == nil {
		return nil
	}
	if v.busy {
		a.noteStatus(lvlWarn, "an action is already running — cancel it in the task list (t) first")
		return nil
	}
	sys := v.sys
	d := &dialog{kind: dlgPkgPlan, title: title, width: pkgDialogWidth, danger: plan.Action != pkgs.Search && plan.Action != pkgs.Update}
	var body []dline
	body = append(body, text(fmt.Sprintf("System: %s · %s", sys.OSName, sys.Manager.Name())))
	if plan.NeedsFile != "" {
		body = append(body, path("Package file: "+plan.NeedsFile))
	}
	body = append(body, blank(), text("The commands that will run, in order:"))
	body = append(body, planLines(plan, sys)...)
	body = append(body, planPrograms(plan, sys)...)
	switch {
	case plan.Action == pkgs.Search:
		body = append(body, blank(), hint("Searching changes nothing; the results appear in the output below the list."))
	case sys.Sudo != "" && planNeedsRoot(plan):
		body = append(body, blank(), warn(sys.Sudo+" may ask for your password. The prompt appears in the task's output, because TwinPane keeps the terminal."))
	case planNeedsRoot(plan) && sys.Sudo == "" && !sys.Root:
		body = append(body, blank(), warn("This needs administrator rights and no sudo, doas or pkexec was found, so it will most likely fail."))
	case plan.Action == pkgs.InstallFile && plan.Commands[0].Argv[0] == "install":
		body = append(body, blank(), hint("Nothing is elevated: an AppImage belongs to your user, and goes in ~/Applications."))
	}
	d.body = body
	label := "Run (y)"
	if plan.Action == pkgs.Search {
		label = "Search (y)"
	} else if plan.Action == pkgs.Update {
		label = "Refresh (y)"
	}
	d.buttons = []button{
		{label: "Cancel (Esc)", run: func(a *App) tea.Cmd { a.dialog = nil; return nil }},
		{label: label, key: "y", danger: plan.Action != pkgs.Search && plan.Action != pkgs.Update, run: func(a *App) tea.Cmd {
			a.dialog = nil
			return a.startPkgPlan(plan)
		}},
	}
	d.onEsc = d.buttons[0].run
	a.dialog = d
	return nil
}

// planLines is the confirmation's list of commands: what a user would type,
// with the elevation program in front of the commands that need it. The
// programs are shown by name, with their full paths listed once underneath
// (planPrograms), because a command line that wraps three times is harder to
// check than a short exact one next to the path it resolves to.
func planLines(plan pkgs.Plan, sys pkgs.System) []dline {
	out := []dline{}
	for i, c := range plan.Commands {
		argv := append([]string{}, c.Argv...)
		if len(argv) > 0 {
			argv[0] = filepath.Base(argv[0])
		}
		line := strings.Join(argv, " ")
		if c.NeedsRoot && sys.Sudo != "" {
			line = filepath.Base(sys.Sudo) + " " + line
		}
		out = append(out, text(fmt.Sprintf("%d. %s", i+1, line)))
		if c.Why != "" {
			out = append(out, hint("   "+c.Why))
		}
	}
	return out
}

// planPrograms names the programs a plan runs, with their full paths, once.
func planPrograms(plan pkgs.Plan, sys pkgs.System) []dline {
	seen := map[string]bool{}
	var lines []dline
	add := func(path string) {
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		lines = append(lines, hint("   "+filepath.Base(path)+" is "+path))
	}
	for _, c := range plan.Commands {
		if len(c.Argv) > 0 {
			add(c.Argv[0])
		}
		if c.NeedsRoot {
			add(sys.Sudo)
		}
	}
	return lines
}

// planNeedsRoot reports whether any command of the plan is elevated.
func planNeedsRoot(p pkgs.Plan) bool {
	for _, c := range p.Commands {
		if c.NeedsRoot {
			return true
		}
	}
	return false
}

// opPkgDoneMsg carries a finished plan.
type opPkgDoneMsg struct {
	id  int
	res pkgs.Result
}

// startPkgPlan runs the confirmed plan as a background task, like every other
// operation: the task list shows it, the notice reports it, and Esc on the
// screen leaves it running, because leaving a screen is not cancelling a
// task — Ctrl+C or the task list does that.
func (a *App) startPkgPlan(plan pkgs.Plan) tea.Cmd {
	v := a.pkgScr
	if v == nil {
		return nil
	}
	title := "Packages: " + string(plan.Action)
	if plan.NeedsFile != "" {
		title = "Install " + filepath.Base(plan.NeedsFile)
	}
	targets := []string{}
	if plan.NeedsFile != "" {
		targets = append(targets, plan.NeedsFile)
	}
	s, ctx := a.newSession(title, a.active, targets)
	a.historyTouch(s)
	v.busy, v.runID = true, s.id
	h := a.hooks(ctx, s)
	sys := v.sys
	go func() {
		res := pkgs.Run(ctx, sys, plan, h)
		s.events <- opPkgDoneMsg{s.id, res}
	}()
	return tea.Batch(a.startCmds(s))
}

// finishPkg records a finished plan. One outcome, one message: the transcript
// goes to the task's details (and under the list when the screen is still
// open), the notification carries the summary, and a change to what is
// installed makes the screen read the list again, so it agrees with the
// system when the user comes back to it.
func (a *App) finishPkg(s *opSession, res pkgs.Result) tea.Cmd {
	if a.pkgRunID == s.id {
		a.pkgRunID = 0
	}
	v := a.pkgScr
	if v != nil && v.runID == s.id {
		v.busy = false
		v.output = res.Output
	}
	var cmd tea.Cmd
	if res.OK() && v != nil && changedPackages(res.Plan) {
		cmd = a.loadPackagesCmd()
	}
	details := []string{}
	if res.Output != "" {
		details = append(details, tailBlock(res.Output, 12)...)
	}
	state := taskOutcome(res.Canceled, res.Err, 0, false)
	level := lvlOK
	switch {
	case res.Canceled:
		level = lvlWarn
	case res.Err != nil:
		level = lvlErr
	}
	summary := res.Summary()
	switch {
	case res.Plan.Action == pkgs.Search && res.OK():
		// A search changes nothing on purpose: say what it printed, not "done".
		summary = "Search finished — " + firstNonEmptyLine(res.Output, "no results were printed")
	case res.Plan.NeedsFile != "" && res.OK():
		summary = "Installed " + filepath.Base(res.Plan.NeedsFile)
	}
	s.hist.errors = nil
	if res.Err != nil {
		s.hist.errors = []string{errText(res.Err)}
	}
	if res.Plan.NeedsFile != "" {
		s.hist.result = "package file " + filepath.Base(res.Plan.NeedsFile)
	}
	body := []string{}
	if res.Err != nil {
		body = append(body, detailsBody(s.hist.errors)...)
	}
	a.taskResult(s, level, operationHeading("Packages", res.Err != nil, res.Canceled, false), summary, body...)
	a.setStatusRow("", lvlInfo)
	a.finishTask(s, state, summary, details...)
	return cmd
}

// changedPackages reports whether a plan changed what is installed, so the
// installed list has to be read again.
func changedPackages(p pkgs.Plan) bool {
	switch p.Action {
	case pkgs.Install, pkgs.InstallFile, pkgs.Remove, pkgs.Upgrade:
		return true
	}
	return false
}

func firstNonEmptyLine(s, fallback string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "$ ") {
			return l
		}
	}
	return fallback
}

// tailBlock is the last n lines of a transcript, as task detail lines.
func tailBlock(s string, n int) []string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = append([]string{fmt.Sprintf("… %d earlier lines", len(lines)-n)}, lines[len(lines)-n:]...)
	}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, strings.TrimRight(l, " "))
	}
	return out
}

// renderPackages draws the screen.
func (a *App) pkgViewRender(height int) string {
	v := a.pkgScr
	if v == nil || height <= 0 {
		return ""
	}
	th := a.theme
	innerW := max(1, a.width-3)
	lines := []string{th.Summary.Render(fitWidth(" "+a.pkgTabs(), innerW)), ""}
	switch {
	case v.tab == tabRepos:
		lines = append(lines, a.pkgRepoTab(innerW)...)
	default:
		lines = append(lines, a.pkgInstalledTab(innerW)...)
	}
	if v.output != "" {
		lines = append(lines, "")
		for _, l := range tailBlock(v.output, 4) {
			lines = append(lines, " "+th.Summary.Render(fitWidth(l, innerW-1)))
		}
	}
	thumb := make([]bool, max(0, height-2))
	if start := pkgListTop - 1; v.tab == tabInstalled && len(v.filter) > a.pkgRows() && len(thumb) > start {
		cells := scrollbar.Cells(len(v.filter), a.pkgRows(), v.offset, len(thumb)-start)
		for i, on := range cells {
			if on && start+i < len(thumb) {
				thumb[start+i] = true
			}
		}
	}
	right := fmt.Sprintf("%s · %s", v.sys.OSName, v.sys.Manager.Name())
	if v.sys.Sudo != "" && !v.sys.Root {
		right += " · " + filepath.Base(v.sys.Sudo)
	}
	box := sectionBox(th, "Packages", right, lines, a.width, height, true, thumb)
	return strings.Join(fitBlock(box, height, a.width), "\n")
}

// pkgTabs is the row that names the two halves and which is shown.
func (a *App) pkgTabs() string {
	v := a.pkgScr
	if v == nil {
		return ""
	}
	installed := "Installed"
	repo := "Repositories"
	if v.tab == tabInstalled {
		installed = "▸ Installed"
	} else {
		repo = "▸ Repositories"
	}
	n := len(v.list)
	return fmt.Sprintf("%s (%d)   %s   ·   Tab switches", installed, n, repo)
}

// pkgInstalledTab is the list of installed packages.
func (a *App) pkgInstalledTab(w int) []string {
	v := a.pkgScr
	out := a.pkgFilterLine(w)
	switch {
	case v.loading:
		return append(out, " "+a.theme.Summary.Render("Reading the installed packages…"))
	case v.err != nil:
		return append(out, " "+a.theme.Error.Render(fitWidth("cannot read them: "+errText(v.err), w-1)))
	case len(v.filter) == 0 && v.query != "":
		return append(out, " "+a.theme.Summary.Render("Nothing matches “"+v.query+"”."))
	case len(v.filter) == 0 && v.sys.Manager == pkgs.MSI:
		return append(out, " "+a.theme.Summary.Render(fitWidth(pkgs.MSIUninstallHint+". I on an .msi or .exe installs one.", w-1)))
	case len(v.filter) == 0:
		return append(out, " "+a.theme.Summary.Render("The package manager lists nothing installed."))
	}
	a.pkgScrollIntoView()
	out = append(out, a.theme.ColumnHeader.Render(fitWidth(" "+fmt.Sprintf("%-36s %-26s %10s", "Name", "Version", "Size"), w-1)))
	rows := a.pkgRows()
	for i := v.offset; i < len(v.filter) && i < v.offset+rows; i++ {
		out = append(out, a.pkgRow(v.filter[i], i == v.sel, w))
	}
	return out
}

// pkgFilterLine is the Installed tab's filter field. It shows where typing
// goes, because on this screen letters are both search input and actions.
func (a *App) pkgFilterLine(w int) []string {
	v := a.pkgScr
	if !v.editing {
		shown := a.theme.Summary.Render("press u to filter the list")
		if v.query != "" {
			shown = v.query + a.theme.Summary.Render("   · u to change it")
		}
		return []string{" " + shown}
	}
	return []string{" " + a.theme.Summary.Render("Filter: ") + v.query + "█" + a.theme.Summary.Render("   · ⏎ done · Esc clears")}
}

// pkgRow draws one package.
func (a *App) pkgRow(p pkgs.Package, selected bool, w int) string {
	th := a.theme
	name := fsys.SanitizeName(p.Name)
	ver := p.Version
	size := pkgs.HumanSize(p.Size)
	if p.Size == 0 {
		size = "—"
	}
	nameW := min(36, max(12, w/3))
	verW := min(26, max(10, w/4))
	line := fmt.Sprintf(" %-*s %-*s %8s", nameW, truncPlain(name, nameW), verW, truncPlain(ver, verW), size)
	line = fitWidth(line, w)
	if selected {
		return th.CursorActive.Render(fitWidth("▸"+strings.TrimPrefix(line, " "), w))
	}
	return line
}

// pkgRepoTab is the query field and, under it, what Enter does.
func (a *App) pkgRepoTab(w int) []string {
	v := a.pkgScr
	field := " " + a.theme.Summary.Render("Find: ") + v.query
	if v.editing {
		field += "█"
	} else {
		field += a.theme.Summary.Render("   · u to type")
	}
	out := []string{field, ""}
	switch {
	case v.busy:
		out = append(out, " "+a.theme.Summary.Render("An action is running — its output appears here and in the task list (t)."))
	case v.output != "":
		out = append(out, " "+a.theme.Summary.Render("Output of the last action is under the list."))
	default:
		out = append(out, " "+a.theme.Summary.Render(fitWidth("Enter searches the repositories; i installs the name as typed; U refreshes the lists.", w-1)))
	}
	out = append(out,
		" "+a.theme.Summary.Render(fitWidth("The results are printed as the manager prints them, in the output below the list.", w-1)),
		" "+a.theme.Summary.Render(fitWidth("Enter searches; i installs the name as typed (after showing the command).", w-1)),
	)
	return out
}

// truncPlain shortens a string to w cells without ellipsis styling.
func truncPlain(s string, w int) string {
	r := []rune(s)
	if len(r) <= w {
		return s
	}
	if w <= 1 {
		return string(r[:w])
	}
	return string(r[:w-1]) + "…"
}

// pkgHints is the bar's content on this screen.
func (a *App) pkgHints() []barItem {
	v := a.pkgScr
	out := []barItem{item("Tab", "installed / repositories", "")}
	if v != nil && v.tab == tabInstalled {
		out = append(out, item("↑↓", "move", ""), a.bind("packages.filter", "filter"))
		if v.sys.Manager != pkgs.MSI {
			out = append(out, a.bind("packages.remove", "remove"))
		}
	} else {
		out = append(out, a.bind("packages.filter", "type"), item("Enter", "search", ""), a.bind("packages.install", "install"), a.bind("packages.update", "refresh lists"))
	}
	return append(out, a.bind("packages.close", "close"))
}

// openPackageFile is what `I` does in the panels when the cursor (or the
// selection) is a package file: it plans the installation and asks.
func (a *App) openPackageFile() tea.Cmd {
	p := a.ActivePanel()
	if a.refuseInArchive("Installing from inside an archive") {
		return nil
	}
	targets := p.Targets()
	if len(targets) != 1 {
		a.noteStatus(lvlErr, "put the cursor on one package file (or mark exactly one)")
		return nil
	}
	t := targets[0]
	if t.IsDir || !t.Mode.IsRegular() {
		a.noteStatus(lvlErr, t.Name+" is not a package file")
		return nil
	}
	format, ok := a.pkgFormatFor(t.Name)
	if !ok {
		a.noteStatus(lvlErr, t.Name+" is not a package TwinPane can install ("+pkgExtList()+")")
		return nil
	}
	sys := a.detectPackages()
	plan := pkgs.PlanFile(sys, format, t.Path)
	if plan.Empty() {
		if !sys.Available() {
			why := sys.Why
			if why == "" {
				why = "no known package manager"
			}
			a.noteStatus(lvlErr, "cannot install "+t.Name+": "+why)
			return nil
		}
		a.noteStatus(lvlErr, t.Name+" is a "+format.Name+" but this system installs "+pkgs.WantedExt(sys.Manager)+" packages")
		return nil
	}
	return a.pkgConfirmFile(plan, format, sys)
}

// pkgConfirmFile is the package file's plan confirmation, shown without the
// screen (there is no list to come back to).
func (a *App) pkgConfirmFile(plan pkgs.Plan, format pkgs.Format, sys pkgs.System) tea.Cmd {
	d := &dialog{kind: dlgPkgPlan, title: "Install " + filepath.Base(plan.NeedsFile), width: pkgDialogWidth, danger: true}
	body := []dline{
		text(format.Name + " · " + format.About),
		text(fmt.Sprintf("System: %s · %s", sys.OSName, sys.Manager.Name())),
		path("Package file: " + plan.NeedsFile),
		blank(),
		text("The commands that will run, in order:"),
	}
	body = append(body, planLines(plan, sys)...)
	body = append(body, planPrograms(plan, sys)...)
	if planNeedsRoot(plan) && sys.Sudo != "" {
		body = append(body, blank(), warn(sys.Sudo+" will ask for your password in the task's output below the panels."))
	}
	if format.Ext == ".appimage" {
		body = append(body, blank(), hint("An AppImage is not a system package: it is copied to ~/Applications and made executable, with no elevation at all."))
	}
	d.body = body
	d.buttons = []button{
		{label: "Cancel (Esc)", run: func(a *App) tea.Cmd { a.dialog = nil; return nil }},
		{label: "Run (y)", key: "y", danger: true, run: func(a *App) tea.Cmd {
			a.dialog = nil
			return a.startPkgFile(plan, sys)
		}},
	}
	d.onEsc = d.buttons[0].run
	a.dialog = d
	return nil
}

// startPkgFile runs a package file's plan without the screen.
func (a *App) startPkgFile(plan pkgs.Plan, sys pkgs.System) tea.Cmd {
	s, ctx := a.newSession("Install "+filepath.Base(plan.NeedsFile), a.active, []string{plan.NeedsFile})
	a.historyTouch(s)
	a.pkgRunID = s.id
	h := a.hooks(ctx, s)
	go func() {
		res := pkgs.Run(ctx, sys, plan, h)
		s.events <- opPkgDoneMsg{s.id, res}
	}()
	return tea.Batch(a.startCmds(s))
}

// pkgDialogWidth is how wide the plan is allowed to be: a command with a full
// path in it should fit on one line.
const pkgDialogWidth = 96

// pkgListTop is the screen row of the first package: the title line, the top
// border, the tab row, the blank under it, the filter field and the column
// header come before it. The box's first body row is therefore
// pkgListTop-1 within the body.
const pkgListTop = 6

// pkgMouse handles the wheel and taps on the screen. Only the Installed tab
// has a list; on the Repositories tab a tap does nothing, because the query
// field is where the cursor already is.
func (a *App) pkgMouse(ev tea.MouseEvent) tea.Cmd {
	v := a.pkgScr
	if v == nil || v.tab != tabInstalled {
		return nil
	}
	if ev.IsWheel() {
		v.offset -= wheelDelta(ev)
		if v.offset < 0 {
			v.offset = 0
		}
		if rows := a.pkgRows(); v.offset > len(v.filter)-rows {
			v.offset = max(0, len(v.filter)-rows)
		}
		return nil
	}
	if ev.Action != tea.MouseActionPress || ev.Button != tea.MouseButtonLeft {
		return nil
	}
	idx := v.offset + ev.Y - pkgListTop
	if idx < 0 || idx >= len(v.filter) {
		return nil
	}
	v.sel = idx
	return nil
}

// pkgExtList names the package formats in the refusal messages.
func pkgExtList() string {
	exts := make([]string, 0, len(pkgs.Formats))
	for _, f := range pkgs.Formats {
		exts = append(exts, f.Ext)
	}
	return strings.Join(exts, ", ")
}

// pkgFileUnderCursor reports whether the panel's target is a package file this
// system could install, so that I installs it instead of opening the screen.
func (a *App) pkgFileUnderCursor(p *panel.Panel) bool {
	targets := p.Targets()
	if len(targets) != 1 || targets[0].IsDir || !targets[0].Mode.IsRegular() {
		return false
	}
	_, ok := a.pkgFormatFor(targets[0].Name)
	return ok
}

// pkgFormatFor recognises a package file. A .exe is an installer on Windows
// and just an executable anywhere else, so on other systems it is not offered
// as one (and I opens the screen instead of refusing the file).
func (a *App) pkgFormatFor(name string) (pkgs.Format, bool) {
	f, ok := pkgs.FormatOf(name)
	if ok && f.Ext == ".exe" && a.goos != "windows" {
		return pkgs.Format{}, false
	}
	return f, ok
}
