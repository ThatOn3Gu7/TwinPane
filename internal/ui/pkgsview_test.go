package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ThatOn3Gu7/TwinPane/internal/pkgs"
)

// The Packages screen (I): nothing runs before the exact command line is on
// screen, an action in progress stays in the task list, and a package file
// marked in the panel installs without opening the screen.

// fakeApt installs a fake `apt` (and `dpkg-query`) in the test's temp root and
// points detection at it, so the Debian path can be exercised on any machine.
// The script records what it was given and prints something apt-like.
func fakeApt(t *testing.T, h *harness, env *opsEnv) string {
	t.Helper()
	dir := filepath.Join(env.root, "pkgbin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "calls.log")
	apt := filepath.Join(dir, "apt")
	body := "#!/bin/sh\n" +
		"echo \"$@\" >> " + log + "\n" +
		"case \"$1\" in\n" +
		"  install) echo 'Setting up htop (3.2.2-1) ...'; exit 0 ;;\n" +
		"  remove) echo 'Removing htop ...'; exit 0 ;;\n" +
		"  update) echo 'Reading package lists... Done'; exit 0 ;;\n" +
		"  search) echo 'htop - interactive process viewer'; exit 0 ;;\n" +
		"esac\n" +
		"exit 0\n"
	if err := os.WriteFile(apt, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	query := filepath.Join(dir, "dpkg-query")
	qbody := "#!/bin/sh\n" +
		"printf 'htop\\t3.2.2-1\\t420\\n'\n" +
		"printf 'bash\\t5.2.15-2\\t7000\\n'\n"
	if err := os.WriteFile(query, []byte(qbody), 0o755); err != nil {
		t.Fatal(err)
	}
	sudo := filepath.Join(dir, "sudo")
	if err := os.WriteFile(sudo, []byte("#!/bin/sh\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.a.pkgDetect = func() pkgs.System {
		return pkgs.System{Manager: pkgs.DPKG, Tool: apt, Query: query, OSName: "Debian", Sudo: sudo}
	}
	return log
}

// pkgApp is an app whose package detection answers "Debian with apt" and whose
// installed list comes from the fake dpkg-query.
func pkgApp(t *testing.T) (*harness, *opsEnv, string) {
	t.Helper()
	h, env := newOpsApp(t, nil, nil)
	log := fakeApt(t, h, env)
	return h, env, log
}

// openPkgs presses I and waits for the installed list.
func openPkgs(t *testing.T, h *harness) {
	t.Helper()
	h.press("I")
	h.until("the Packages screen", func() bool { return h.a.pkgScr != nil && h.a.pkgScr.loaded })
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// I opens the screen, lists what is installed, and Esc closes it again.
func TestPackagesScreenListsInstalled(t *testing.T) {
	h, _, _ := pkgApp(t)
	openPkgs(t, h)
	v := h.view()
	for _, want := range []string{"Packages", "Installed (2)", "Repositories", "htop", "3.2.2-1", "bash", "Debian"} {
		if !strings.Contains(v, want) {
			t.Errorf("the screen lacks %q:\n%s", want, v)
		}
	}
	if !strings.Contains(h.footer(), "close") {
		t.Errorf("the hint bar has no close chip: %q", h.footer())
	}
	h.press("esc")
	if h.a.pkgScr != nil {
		t.Fatal("Esc did not close the screen")
	}
}

// The filter narrows the list, and the tabs swap halves.
func TestPackagesFilterAndTabs(t *testing.T) {
	h, _, _ := pkgApp(t)
	openPkgs(t, h)
	h.press("u")      // u puts the cursor in the field
	h.press("z", "z") // typed into the filter, not an action
	if got := h.a.pkgScr.query; got != "zz" {
		t.Fatalf("filter %q", got)
	}
	if len(h.a.pkgScr.filter) != 0 {
		t.Fatalf("the filter did not narrow the list: %v", h.a.pkgScr.filter)
	}
	if v := h.view(); !strings.Contains(v, "Nothing matches") {
		t.Errorf("no empty state:\n%s", v)
	}
	h.press("ctrl+u")
	h.press("b", "a")
	if len(h.a.pkgScr.filter) != 1 || h.a.pkgScr.filter[0].Name != "bash" {
		t.Fatalf("the filter did not find bash: %v", h.a.pkgScr.filter)
	}
	h.press("esc")
	if h.a.pkgScr.editing {
		t.Fatal("Esc did not leave the filter field")
	}
	h.press("u", "ctrl+u", "esc")
	if h.a.pkgScr.query != "" || len(h.a.pkgScr.filter) != 2 {
		t.Fatalf("the filter was not cleared (%q, %d)", h.a.pkgScr.query, len(h.a.pkgScr.filter))
	}
	h.press("tab")
	if h.a.pkgScr.tab != tabRepos {
		t.Fatal("Tab did not reach the Repositories half")
	}
	if v := h.view(); !strings.Contains(v, "Find:") || !strings.Contains(v, "search") {
		t.Errorf("the Repositories tab lacks its field:\n%s", v)
	}
	h.press("tab")
	if h.a.pkgScr.tab != tabInstalled {
		t.Fatal("Tab did not come back")
	}
}

// Removing a package shows the exact command first; nothing runs until the
// dialog is confirmed, and the list is read again afterwards.
func TestPackagesRemoveShowsCommandFirst(t *testing.T) {
	h, _, log := pkgApp(t)
	openPkgs(t, h)
	h.focusInstalled("bash")
	h.press("d")
	h.waitDialog(dlgPkgPlan)
	v := h.view()
	if !strings.Contains(v, "apt remove -y bash") {
		t.Errorf("the plan does not name the command:\n%s", v)
	}
	if !strings.Contains(v, "sudo apt remove -y bash") {
		t.Errorf("the plan does not show the elevation:\n%s", v)
	}
	if got := readLog(t, log); got != "" {
		t.Fatalf("something ran before the confirmation: %q", got)
	}
	h.press("esc")
	if h.a.dialog != nil {
		t.Fatal("Esc did not cancel the plan")
	}
	if got := readLog(t, log); got != "" {
		t.Fatalf("cancelling still ran a command: %q", got)
	}
	// And now for real.
	h.press("d")
	h.waitDialog(dlgPkgPlan)
	h.press("y")
	h.until("the removal to finish", func() bool { return !h.a.pkgScr.busy })
	if got := readLog(t, log); !strings.Contains(got, "remove -y bash") {
		t.Fatalf("the confirmed command did not run: %q", got)
	}
	if got := h.reported(); !strings.Contains(got, "Package action finished") {
		t.Fatalf("no outcome reported: %q", got)
	}
}

// A repository search is a plan too: Enter asks, nothing runs before.
func TestPackagesSearchAsksFirst(t *testing.T) {
	h, _, log := pkgApp(t)
	openPkgs(t, h)
	h.press("tab") // the field is ready for typing
	h.press("h", "t", "o", "p")
	if got := h.a.pkgScr.query; got != "htop" {
		t.Fatalf("typed %q", got)
	}
	h.press("enter")
	h.waitDialog(dlgPkgPlan)
	if v := h.view(); !strings.Contains(v, "apt search htop") {
		t.Errorf("the search plan lacks the command:\n%s", v)
	}
	if got := readLog(t, log); got != "" {
		t.Fatalf("the search ran before the confirmation: %q", got)
	}
	h.press("y")
	h.until("the search to finish", func() bool { return !h.a.pkgScr.busy })
	if got := readLog(t, log); !strings.Contains(got, "search htop") {
		t.Fatalf("the search did not run: %q", got)
	}
	if got := h.reported(); !strings.Contains(got, "htop - interactive process viewer") {
		t.Fatalf("the result is not reported: %q", got)
	}
}

// i installs a name from the Repositories tab, again only after the plan.
func TestPackagesInstallByName(t *testing.T) {
	h, _, log := pkgApp(t)
	openPkgs(t, h)
	h.press("tab")
	h.press("r", "i", "p", "g", "r", "e", "p")
	h.press("esc") // the field gives the keyboard back...
	h.press("i")   // ...and i asks to install what is in it
	h.waitDialog(dlgPkgPlan)
	if v := h.view(); !strings.Contains(v, "apt install -y ripgrep") {
		t.Errorf("the plan lacks the install line:\n%s", v)
	}
	h.press("y")
	h.until("the install to finish", func() bool { return !h.a.pkgScr.busy })
	if got := readLog(t, log); !strings.Contains(got, "install -y ripgrep") {
		t.Fatalf("the install did not run: %q", got)
	}
}

// A name that is not a package name is refused before any command is built.
func TestPackagesInstallRefusesBadName(t *testing.T) {
	h, _, log := pkgApp(t)
	openPkgs(t, h)
	h.press("tab")
	h.press("r", "m", " ", "-", "r", "f", " ", "/")
	h.press("esc")
	h.press("i")
	if h.a.dialog != nil {
		t.Fatal("a non-name still opened a confirmation")
	}
	if got := h.reported(); !strings.Contains(got, "not a package name") {
		t.Fatalf("no refusal: %q", got)
	}
	if got := readLog(t, log); got != "" {
		t.Fatalf("a refused name still ran something: %q", got)
	}
}

// I on a package file in the panels installs it without opening the screen,
// and the plan says so first.
func TestPackagesInstallFileFromPanel(t *testing.T) {
	h, env, log := pkgApp(t)
	deb := filepath.Join(env.src, "hello.deb")
	if err := os.WriteFile(deb, []byte("not really a deb"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.exec(h.a.Panel(0).Load(env.src, "", 0))
	h.until("the panel to list the file", func() bool { return !h.a.Panel(0).Loading() })
	h.focus("hello.deb")
	h.press("I")
	if h.a.pkgScr != nil {
		t.Fatal("I on a package file opened the screen instead of installing it")
	}
	h.waitDialog(dlgPkgPlan)
	if v := h.view(); !strings.Contains(v, "apt install -y "+deb) {
		t.Errorf("the plan lacks the install line:\n%s", v)
	}
	if got := readLog(t, log); got != "" {
		t.Fatalf("something ran before the confirmation: %q", got)
	}
	h.press("y")
	h.until("the file installation to finish", func() bool { return h.a.pkgRunID == 0 })
	if got := readLog(t, log); !strings.Contains(got, "install -y "+deb) {
		t.Fatalf("the install did not run: %q", got)
	}
	if got := h.reported(); !strings.Contains(got, "Installed hello.deb") {
		t.Fatalf("no outcome reported: %q", got)
	}
}

// A .rpm on a Debian system is refused, with the format it does install.
func TestPackagesWrongFormatIsRefused(t *testing.T) {
	h, env, _ := pkgApp(t)
	if err := os.WriteFile(filepath.Join(env.src, "thing.rpm"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.exec(h.a.Panel(0).Load(env.src, "", 0))
	h.until("the panel to list the file", func() bool { return !h.a.Panel(0).Loading() })
	h.focus("thing.rpm")
	h.press("I")
	if h.a.dialog != nil {
		t.Fatal("a mismatched package file still asked to run")
	}
	got := h.reported()
	if !strings.Contains(got, ".rpm") || !strings.Contains(got, ".deb") {
		t.Fatalf("the refusal does not say what happened: %q", got)
	}
}

// A machine with no package manager says so instead of opening an empty
// screen.
func TestPackagesUnavailableOnUnknownSystem(t *testing.T) {
	h, _ := newOpsApp(t, nil, nil)
	h.a.pkgDetect = func() pkgs.System {
		return pkgs.System{Why: "no known package manager was found"}
	}
	h.press("I")
	if h.a.pkgScr != nil {
		t.Fatal("the screen opened without a package manager")
	}
	if got := h.reported(); !strings.Contains(got, "not available") {
		t.Fatalf("no explanation: %q", got)
	}
}

// Esc while an action runs closes the screen but not the action: it stays in
// the task list, and the screen says so on the way out.
func TestPackagesCloseWhileRunning(t *testing.T) {
	h, _, _ := pkgApp(t)
	openPkgs(t, h)
	h.setSlowApt()
	h.focusInstalled("htop")
	h.press("d")
	h.waitDialog(dlgPkgPlan)
	h.press("y")
	h.press("esc")
	if h.a.pkgScr != nil {
		t.Fatal("Esc did not close the screen")
	}
	if got := h.reported(); !strings.Contains(got, "keeps running") {
		t.Fatalf("no explanation: %q", got)
	}
	h.until("the action to finish", func() bool {
		s := h.a.tasks.latestActive()
		return s == nil
	})
	if got := h.reported(); !strings.Contains(got, "Package action finished") {
		t.Fatalf("the outcome was lost with the screen: %q", got)
	}
}

// setSlowApt makes the fake apt take a moment, so a key can arrive while it
// runs.
func (h *harness) setSlowApt() {
	sys := h.a.pkgDetect()
	dir := filepath.Dir(sys.Tool)
	slow := filepath.Join(dir, "apt-slow")
	body := "#!/bin/sh\nsleep 0.4\nexec " + sys.Tool + " \"$@\"\n"
	if err := os.WriteFile(slow, []byte(body), 0o755); err != nil {
		h.t.Fatal(err)
	}
	sys.Tool = slow
	h.a.pkgDetect = func() pkgs.System { return sys }
	// The screen was opened with the old plan source; point it at the slow one.
	h.a.pkgScr.sys.Tool = slow
}

// A tap on a package row moves the highlight there, and the wheel scrolls.
func TestPackagesTapSelectsRow(t *testing.T) {
	h, _, _ := pkgApp(t)
	openPkgs(t, h)
	row := -1
	for i, line := range strings.Split(h.view(), "\n") {
		if strings.Contains(line, "bash") && strings.Contains(line, "5.2.15-2") {
			row = i
		}
	}
	if row < 0 {
		t.Fatal("the bash row is not on screen")
	}
	h.tap(5, row)
	if v := h.a.pkgScr; v.sel != 1 || v.filter[v.sel].Name != "bash" {
		t.Fatalf("a tap on the row selected %d (%v)", v.sel, v.filter)
	}
	h.wheel(5, row, 1)
	if h.a.pkgScr.offset != 0 {
		t.Fatalf("the wheel scrolled an already short list to %d", h.a.pkgScr.offset)
	}
}

// focusInstalled moves the screen's highlight to a package by name.
func (h *harness) focusInstalled(name string) {
	h.t.Helper()
	v := h.a.pkgScr
	for i, p := range v.filter {
		if p.Name == name {
			v.sel = i
			return
		}
	}
	h.t.Fatalf("package %q is not in the list", name)
}

// A .exe is an installer only on Windows; elsewhere I opens the screen rather
// than offering to install a program this system cannot.
func TestPackagesExeIsWindowsOnly(t *testing.T) {
	h, env, _ := pkgApp(t)
	if err := os.WriteFile(filepath.Join(env.src, "setup.exe"), []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.exec(h.a.Panel(0).Load(env.src, "", 0))
	h.until("the panel to list the file", func() bool { return !h.a.Panel(0).Loading() })
	h.focus("setup.exe")
	if h.a.pkgFileUnderCursor(h.a.ActivePanel()) {
		t.Fatal("a .exe is offered as an installer on Linux")
	}
	h.press("I")
	if h.a.pkgScr == nil {
		t.Fatal("I on a .exe did not open the screen")
	}
}
