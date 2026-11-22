// Package pkgs installs and removes system packages with the programs the
// system already has: dpkg/apt on Debian and Ubuntu, pacman on Arch, rpm/dnf
// on Fedora and openSUSE, apk on Alpine and postmarketOS, pkg on Termux, and
// msiexec on Windows.
//
// Nothing is invented and nothing is silently elevated. Every action is a
// command line the user can read before it runs, built from a table of known
// formats and known package managers; TwinPane never writes to a system
// directory itself, and it never runs sudo — it runs the package manager and
// lets that ask, because the terminal it runs in belongs to TwinPane, so the
// password prompt lands in the task's output where the user can see it.
//
// The package knows nothing about the user interface: callers detect the
// system (Detect), look at what is installed (Installed), read a package file
// (ReadFile), and plan an action (Plan) whose Commands the caller confirms and
// then runs (Run).
package pkgs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Manager identifies the program that owns packages on this system.
type Manager string

const (
	None   Manager = ""
	DPKG   Manager = "dpkg"   // Debian, Ubuntu, Mint, Kali (via apt for repos)
	Pacman Manager = "pacman" // Arch, Manjaro, EndeavourOS
	RPM    Manager = "rpm"    // Fedora, openSUSE, RHEL (dnf when present)
	APK    Manager = "apk"    // Alpine, postmarketOS
	Termux Manager = "termux" // Termux's own pkg wrapper
	MSI    Manager = "msi"    // Windows (msiexec)
)

// Name is the program's name for the screen.
func (m Manager) Name() string {
	switch m {
	case DPKG:
		return "dpkg / apt"
	case Pacman:
		return "pacman"
	case RPM:
		return "rpm / dnf"
	case APK:
		return "apk"
	case Termux:
		return "pkg (Termux)"
	case MSI:
		return "msiexec (Windows)"
	}
	return "none"
}

// System is what was found on this machine.
type System struct {
	Manager Manager
	// Tool is the absolute path of the program the plans start with (apt,
	// pacman, dnf, apk, pkg or msiexec). Query is the program used to read
	// what is installed (dpkg-query, pacman, rpm, apk, or msiexec itself).
	Tool   string
	Query  string
	OSName string // "Debian", "Arch Linux", … for the screen
	// Sudo is the elevation program found ("" when none, or when the user is
	// root already — then nothing needs elevating).
	Sudo string
	Root bool
	// Geteuid is os.Geteuid in production; tests set Root instead.
	Geteuid func() int
	// Why explains a missing manager.
	Why string
}

// Available reports whether packages can be managed at all.
func (s System) Available() bool { return s.Manager != None && s.Tool != "" }

// NeedsRoot reports whether a plan has to be run through an elevation program.
func (s System) NeedsRoot() bool { return !s.Root }

// Env is what detection looks at (fakes in tests).
type Env struct {
	GOOS     string
	Getenv   func(string) string
	LookPath func(string) (string, error)
	ReadFile func(string) ([]byte, error)
	Geteuid  func() int
}

func (e Env) get(k string) string {
	if e.Getenv == nil {
		return ""
	}
	return e.Getenv(k)
}

// Detect finds the package manager. os-release decides when it can (so a
// Debian-family system without apt is still recognised as dpkg), and the
// programs found on $PATH decide otherwise.
func Detect(env Env) System {
	look := env.LookPath
	if look == nil {
		look = func(string) (string, error) { return "", errors.New("not found") }
	}
	readFile := env.ReadFile
	if readFile == nil {
		readFile = os.ReadFile
	}
	goos := env.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	sys := System{Root: isRoot(env)}
	if sys.Root {
		return detectWith(env, look, readFile, goos, sys)
	}
	// The user is not root: find how to elevate. sudo first, then doas (Alpine,
	// some BSDs), then pkexec (a desktop polkit prompt).
	for _, name := range []string{"sudo", "doas", "pkexec"} {
		if p, err := look(name); err == nil {
			sys.Sudo = p
			break
		}
	}
	return detectWith(env, look, readFile, goos, sys)
}

func isRoot(env Env) bool {
	if env.GOOS == "windows" {
		return true // elevation there is a per-action decision, not a shell one
	}
	if env.Geteuid != nil {
		return env.Geteuid() == 0
	}
	return os.Geteuid() == 0
}

func detectWith(env Env, look func(string) (string, error), readFile func(string) ([]byte, error), goos string, sys System) System {
	find := func(names ...string) string {
		for _, n := range names {
			if p, err := look(n); err == nil {
				return p
			}
		}
		return ""
	}
	if goos == "windows" {
		sys.Manager, sys.OSName = MSI, "Windows"
		sys.Tool = find("msiexec.exe", "msiexec")
		if sys.Tool == "" {
			sys.Why = "msiexec was not found — Windows installers can still be run with `o` (open with the default app)"
		}
		sys.Query = sys.Tool
		return sys
	}
	// Termux first: it is a Debian userland with dpkg, but packages must come
	// from Termux's own repositories through `pkg`.
	if env.get("TERMUX_VERSION") != "" || strings.Contains(env.get("PREFIX"), "/com.termux/") || goos == "android" {
		sys.Manager, sys.OSName = Termux, "Termux"
		sys.Tool = find("pkg")
		sys.Query = find("dpkg-query", "dpkg")
		if sys.Tool == "" {
			sys.Why = "pkg was not found (it is part of Termux itself)"
		} else if sys.Query == "" {
			sys.Query = sys.Tool
		}
		return sys
	}
	// os-release names the family, when it is readable.
	rawRelease := string(readOr(readFile, "/etc/os-release"))
	if strings.TrimSpace(rawRelease) == "" {
		rawRelease = string(readOr(readFile, "/usr/lib/os-release"))
	}
	osr := strings.ToLower(rawRelease)
	switch {
	case strings.Contains(osr, "id=debian") || strings.Contains(osr, "id=ubuntu") || strings.Contains(osr, "id=linuxmint") ||
		strings.Contains(osr, "id_like=debian") || strings.Contains(osr, "id=kali"):
		sys.Manager, sys.OSName = DPKG, osName(rawRelease, "Debian")
	case strings.Contains(osr, "id=arch") || strings.Contains(osr, "id=manjaro") || strings.Contains(osr, "id=endeavouros"):
		sys.Manager, sys.OSName = Pacman, osName(rawRelease, "Arch Linux")
	case strings.Contains(osr, "id=fedora") || strings.Contains(osr, "id=centos") || strings.Contains(osr, "rhel") || strings.Contains(osr, "id=suse") || strings.Contains(osr, "id_like=\"rhel"):
		sys.Manager, sys.OSName = RPM, osName(rawRelease, "Fedora / openSUSE")
	case strings.Contains(osr, "id=alpine") || strings.Contains(osr, "id=postmarketos"):
		sys.Manager, sys.OSName = APK, osName(rawRelease, "Alpine")
	}
	if sys.Manager == None {
		// Fall back to the programs themselves, in the order that is safest:
		// apk and pacman first (they cannot be confused), then apt, then rpm.
		switch {
		case find("apk") != "":
			sys.Manager, sys.OSName = APK, "Alpine"
		case find("pacman") != "":
			sys.Manager, sys.OSName = Pacman, "Arch Linux"
		case find("apt", "apt-get") != "":
			sys.Manager, sys.OSName = DPKG, "Debian"
		case find("dnf", "rpm") != "":
			sys.Manager, sys.OSName = RPM, "Fedora / openSUSE"
		}
	}
	switch sys.Manager {
	case DPKG:
		sys.Tool = find("apt", "apt-get")
		sys.Query = find("dpkg-query", "dpkg")
		if sys.Query == "" {
			sys.Query = sys.Tool
		}
		if sys.Tool == "" {
			sys.Why = "neither apt nor dpkg was found"
		}
	case Pacman:
		sys.Tool = find("pacman")
		sys.Query = sys.Tool
		if sys.Tool == "" {
			sys.Why = "pacman was not found"
		}
	case RPM:
		sys.Tool = find("dnf", "rpm")
		sys.Query = find("rpm")
		if sys.Query == "" {
			sys.Query = sys.Tool
		}
		if sys.Tool == "" {
			sys.Why = "neither dnf nor rpm was found"
		}
	case APK:
		sys.Tool = find("apk")
		sys.Query = sys.Tool
		if sys.Tool == "" {
			sys.Why = "apk was not found"
		}
	default:
		sys.Why = "no known package manager was found (dpkg/apt, pacman, rpm/dnf, apk, pkg or msiexec)"
	}
	return sys
}

// osName reads PRETTY_NAME out of os-release, falling back to a short name.
func osName(raw, fallback string) string {
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(strings.ToLower(line), "pretty_name=") {
			v := strings.Trim(strings.TrimSpace(line[len("pretty_name="):]), `"`)
			if v != "" {
				return v
			}
		}
	}
	return fallback
}

func readOr(read func(string) ([]byte, error), path string) []byte {
	b, err := read(path)
	if err != nil {
		return nil
	}
	return b
}

// Format is a package file TwinPane knows how to install.
type Format struct {
	Ext   string // the extension, lower case
	Name  string // shown to the user
	About string
}

// Formats are the file kinds offered, in the order they are looked for.
var Formats = []Format{
	{".deb", "Debian package", "dpkg -i, then apt -f install for what it needs"},
	{".rpm", "RPM package", "rpm -Uvh, or dnf install for the dependencies"},
	{".pkg.tar.zst", "Arch package", "pacman -U"},
	{".pkg.tar.xz", "Arch package", "pacman -U"},
	{".pkg.tar.gz", "Arch package", "pacman -U"},
	{".apk", "Alpine package", "apk add --allow-untrusted"},
	{".appimage", "AppImage", "made executable and installed for your user — no root needed"},
	{".msi", "Windows installer", "msiexec"},
	{".exe", "Windows program", "run as an installer (needs no package manager)"},
}

// FormatOf returns the format for a file name.
func FormatOf(name string) (Format, bool) {
	n := strings.ToLower(name)
	for _, f := range Formats {
		if strings.HasSuffix(n, f.Ext) && len(n) > len(f.Ext) {
			return f, true
		}
	}
	return Format{}, false
}

// Action is what a plan does.
type Action string

const (
	Install     Action = "install"
	InstallFile Action = "install-file"
	Remove      Action = "remove"
	Update      Action = "update"
	Upgrade     Action = "upgrade"
	Search      Action = "search"
	Refresh     Action = "refresh"
)

// Command is one command line of a plan, shown before it runs.
type Command struct {
	Argv []string
	// NeedsRoot marks the commands that must be elevated. The plan runner
	// puts s.Sudo in front of them (never a shell).
	NeedsRoot bool
	// Why is the one-line description shown next to it.
	Why string
}

func (c Command) String() string { return strings.Join(c.Argv, " ") }

// Plan is what an action will do, before it is run.
type Plan struct {
	Action   Action
	Commands []Command
	// NeedsFile is the package file the plan works on ("-i" style actions).
	NeedsFile string
}

// Empty reports whether the plan would do nothing.
func (p Plan) Empty() bool { return len(p.Commands) == 0 }

// String is the readable form of the whole plan, one command per line, with
// the elevation program in place.
func (p Plan) String(sudo string) string {
	var b strings.Builder
	for i, c := range p.Commands {
		if i > 0 {
			b.WriteString("\n")
		}
		if c.NeedsRoot && sudo != "" {
			b.WriteString(filepath.Base(sudo) + " ")
		}
		b.WriteString(c.String())
	}
	return b.String()
}

// ErrNoManager is returned when the system has no known package manager.
var ErrNoManager = errors.New("no known package manager")

// ErrWrongFormat is returned when a package file does not match the system.
type ErrWrongFormat struct {
	File string
	Ext  string
	Want string
}

func (e *ErrWrongFormat) Error() string {
	return fmt.Sprintf("%s is a %s file; this system installs %s packages", e.File, e.Ext, e.Want)
}

// accepts reports whether the manager can install f.
func (m Manager) accepts(f Format) bool {
	switch m {
	case DPKG, Termux:
		return f.Ext == ".deb"
	case Pacman:
		return f.Ext == ".pkg.tar.zst" || f.Ext == ".pkg.tar.xz" || f.Ext == ".pkg.tar.gz"
	case RPM:
		return f.Ext == ".rpm"
	case APK:
		return f.Ext == ".apk"
	case MSI:
		return f.Ext == ".msi" || f.Ext == ".exe"
	}
	return false
}

// WantedExt is the extension the manager installs, for error messages.
func WantedExt(m Manager) string {
	switch m {
	case DPKG, Termux:
		return ".deb"
	case Pacman:
		return ".pkg.tar.*"
	case RPM:
		return ".rpm"
	case APK:
		return ".apk"
	case MSI:
		return ".msi"
	}
	return "a package"
}

// PlanFile plans the installation of a package file.
//
// An AppImage is not a package at all: it is a single executable, so the plan
// is "make it executable and put it in ~/Applications", which never needs
// root. On Windows a .exe is started as the installer it is.
func PlanFile(sys System, format Format, path string) Plan {
	name := filepath.Base(path)
	p := Plan{Action: InstallFile, NeedsFile: path}
	if !sys.Available() {
		return p
	}
	if format.Ext == ".appimage" {
		dest := filepath.Join(UserAppsDir(), name)
		p.Commands = append(p.Commands,
			Command{Argv: []string{"install", "-Dm", "0755", path, dest}, Why: "copy it into " + shortDir(UserAppsDir()) + " and make it executable"})
		return p
	}
	if !sys.Manager.accepts(format) {
		p.Commands = nil
		p.NeedsFile = ""
		return p
	}
	switch sys.Manager {
	case DPKG:
		// dpkg first: it is the one that reads the file, and apt then fixes
		// whatever the file needs from the repositories.
		p.Commands = append(p.Commands,
			Command{Argv: []string{sys.Tool, "install", "-y", path}, NeedsRoot: true, Why: "install the file and the packages it needs from the repositories"})
	case Termux:
		// Termux installs .deb files the same way dpkg does; `pkg` has no
		// install-a-file form, so dpkg is used and then pkg fixes depends.
		p.Commands = append(p.Commands,
			Command{Argv: []string{sys.Query, "-i", path}, NeedsRoot: true, Why: "install the file (Termux has no root, so this only works for deb files built for it)"})
	case Pacman:
		p.Commands = append(p.Commands,
			Command{Argv: []string{sys.Tool, "-U", "--noconfirm", path}, NeedsRoot: true, Why: "install the package file"})
	case RPM:
		if strings.HasSuffix(filepath.Base(sys.Tool), "dnf") {
			p.Commands = append(p.Commands,
				Command{Argv: []string{sys.Tool, "install", "-y", path}, NeedsRoot: true, Why: "install the file and its dependencies"})
		} else {
			p.Commands = append(p.Commands,
				Command{Argv: []string{sys.Tool, "-Uvh", path}, NeedsRoot: true, Why: "install the package file"})
		}
	case APK:
		p.Commands = append(p.Commands,
			Command{Argv: []string{sys.Tool, "add", "--allow-untrusted", path}, NeedsRoot: true, Why: "install the package file"})
	case MSI:
		p.Commands = append(p.Commands,
			Command{Argv: []string{sys.Tool, "/i", path}, Why: "start the Windows installer (it asks for elevation itself)"})
	}
	return p
}

// PlanInstall plans installing one or more packages by name from the
// repositories the system is configured for.
func PlanInstall(sys System, names []string) Plan {
	p := Plan{Action: Install}
	if !sys.Available() || len(names) == 0 {
		return p
	}
	for _, n := range names {
		if err := ValidName(n); err != nil {
			return Plan{}
		}
	}
	switch sys.Manager {
	case DPKG:
		p.Commands = append(p.Commands, Command{Argv: append([]string{sys.Tool, "install", "-y"}, names...), NeedsRoot: true, Why: "install from the configured repositories"})
	case Termux:
		p.Commands = append(p.Commands, Command{Argv: append([]string{sys.Tool, "install", "-y"}, names...), NeedsRoot: true, Why: "install from Termux's repositories"})
	case Pacman:
		p.Commands = append(p.Commands, Command{Argv: append([]string{sys.Tool, "-S", "--noconfirm"}, names...), NeedsRoot: true, Why: "install from the configured repositories"})
	case RPM:
		p.Commands = append(p.Commands, Command{Argv: append([]string{sys.Tool, "install", "-y"}, names...), NeedsRoot: true, Why: "install from the configured repositories"})
	case APK:
		p.Commands = append(p.Commands, Command{Argv: append([]string{sys.Tool, "add"}, names...), NeedsRoot: true, Why: "install from the configured repositories"})
	}
	return p
}

// PlanRemove plans removing packages by name.
func PlanRemove(sys System, names []string) Plan {
	p := Plan{Action: Remove}
	if !sys.Available() || len(names) == 0 {
		return p
	}
	for _, n := range names {
		if err := ValidName(n); err != nil {
			return Plan{}
		}
	}
	switch sys.Manager {
	case DPKG:
		p.Commands = append(p.Commands, Command{Argv: append([]string{sys.Tool, "remove", "-y"}, names...), NeedsRoot: true, Why: "remove the packages (their configuration files are kept)"})
	case Termux:
		p.Commands = append(p.Commands, Command{Argv: append([]string{sys.Tool, "uninstall", "-y"}, names...), NeedsRoot: true, Why: "remove the packages"})
	case Pacman:
		p.Commands = append(p.Commands, Command{Argv: append([]string{sys.Tool, "-R", "--noconfirm"}, names...), NeedsRoot: true, Why: "remove the packages"})
	case RPM:
		verb := "remove"
		if strings.HasSuffix(filepath.Base(sys.Tool), "dnf") {
			verb = "remove"
		} else {
			verb = "-e"
		}
		p.Commands = append(p.Commands, Command{Argv: append([]string{sys.Tool, verb, "-y"}, names...), NeedsRoot: true, Why: "remove the packages"})
	case APK:
		p.Commands = append(p.Commands, Command{Argv: append([]string{sys.Tool, "del"}, names...), NeedsRoot: true, Why: "remove the packages"})
	case MSI:
		// msiexec removes by product code or by the .msi it was installed
		// from, and Windows does not list either from here: rather than show
		// a command with a placeholder in it, the plan stays empty and the
		// screen explains.
	}
	return p
}

// msiUninstallHint is what the screen says when Windows cannot remove a
// program from here.
// MSIUninstallHint is what the screen says when Windows cannot remove a
// program by name.
const MSIUninstallHint = "Windows removes programs from Settings → Apps (or with I on the .msi file), not from a name list"

// PlanUpdate refreshes the repositories (the "check for updates" step);
// PlanUpgrade installs what they then offer.
func PlanUpdate(sys System) Plan {
	p := Plan{Action: Update}
	if !sys.Available() {
		return p
	}
	switch sys.Manager {
	case DPKG:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "update"}, NeedsRoot: true, Why: "refresh the package lists"})
	case Termux:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "update"}, NeedsRoot: true, Why: "refresh Termux's package lists"})
	case Pacman:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "-Sy"}, NeedsRoot: true, Why: "refresh the package lists"})
	case RPM:
		if strings.HasSuffix(filepath.Base(sys.Tool), "dnf") {
			p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "makecache", "-y"}, NeedsRoot: true, Why: "refresh the package metadata"})
		}
	case APK:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "update"}, NeedsRoot: true, Why: "refresh the package lists"})
	}
	return p
}

// PlanUpgrade upgrades every installed package.
func PlanUpgrade(sys System) Plan {
	p := Plan{Action: Upgrade}
	if !sys.Available() {
		return p
	}
	switch sys.Manager {
	case DPKG:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "upgrade", "-y"}, NeedsRoot: true, Why: "upgrade the installed packages"})
	case Termux:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "upgrade", "-y"}, NeedsRoot: true, Why: "upgrade the installed packages"})
	case Pacman:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "-Su", "--noconfirm"}, NeedsRoot: true, Why: "upgrade the installed packages"})
	case RPM:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "upgrade", "-y"}, NeedsRoot: true, Why: "upgrade the installed packages"})
	case APK:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "upgrade"}, NeedsRoot: true, Why: "upgrade the installed packages"})
	}
	return p
}

// PlanSearch returns the command that searches the repositories. Its output is
// shown in the task's output, not parsed: every manager prints a different
// table, and pretending otherwise would hide results.
func PlanSearch(sys System, term string) Plan {
	p := Plan{Action: Search}
	if !sys.Available() || strings.TrimSpace(term) == "" {
		return p
	}
	switch sys.Manager {
	case DPKG:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "search", term}, Why: "search the repositories"})
	case Termux:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "search", term}, Why: "search Termux's repositories"})
	case Pacman:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "-Ss", term}, Why: "search the repositories"})
	case RPM:
		if strings.HasSuffix(filepath.Base(sys.Tool), "dnf") {
			p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "search", term}, Why: "search the repositories"})
		} else {
			p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "-qa", term + "*"}, Why: "search the installed packages"})
		}
	case APK:
		p.Commands = append(p.Commands, Command{Argv: []string{sys.Tool, "search", term}, Why: "search the repositories"})
	}
	return p
}

// ValidName checks a package name typed by the user: names are passed to the
// manager as arguments, never through a shell, but a name that looks like a
// switch would be read as one, so it is refused.
func ValidName(name string) error {
	n := strings.TrimSpace(name)
	switch {
	case n == "":
		return errors.New("the package name is empty")
	case strings.HasPrefix(n, "-"):
		return fmt.Errorf("%q starts with a dash, which the package manager would read as an option", n)
	case strings.ContainsAny(n, " \t\n\"'`$;&|<>()\\"):
		return fmt.Errorf("%q contains a character a package name cannot have", n)
	}
	return nil
}

// SplitNames splits a typed list on spaces and commas.
func SplitNames(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == ',' || r == '\n'
	})
}

// Env is the resolved environment a plan runs in: the elevation program, and
// the environment variables that keep the manager from asking questions it
// cannot show.
type RunEnv struct {
	Sudo string
	// Env is the environment for the child. It carries DEBIAN_FRONTEND
	// noninteractive etc., so a manager that would open a full-screen
	// question instead prints it, and the task output shows it.
	Env []string
}

// UserAppsDir is where an AppImage goes: ~/Applications, the folder every
// desktop's application menu already scans.
func UserAppsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || home == "/" {
		return ""
	}
	return filepath.Join(home, "Applications")
}

func shortDir(dir string) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(dir, home) {
		return "~" + strings.TrimPrefix(dir, home)
	}
	return dir
}

// ChildEnv is the environment a run needs for the managers to stay
// line-oriented: no full-screen questions, no progress bars, no locale the
// captured output cannot show.
func (s System) ChildEnv() []string {
	env := make([]string, 0, len(os.Environ())+4)
	for _, kv := range os.Environ() {
		// The variables that would make a manager draw a dialog instead of
		// printing are replaced below.
		if strings.HasPrefix(kv, "DEBIAN_FRONTEND=") || strings.HasPrefix(kv, "LC_ALL=") || strings.HasPrefix(kv, "LANG=") || strings.HasPrefix(kv, "DNF") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"DEBIAN_FRONTEND=noninteractive", // apt/dpkg ask in plain text
		"DNF_NONINTERACTIVE=1",
		"LC_ALL=C.UTF-8",
		"TERM=dumb", // no progress bars, no box drawing in the captured output
	)
	return env
}

// IsAppImage reports whether a path is an AppImage that is already installed
// in the user's Applications folder.
func IsAppImage(path string) bool {
	f, ok := FormatOf(path)
	return ok && f.Ext == ".appimage"
}

// SortedNames is a stable, deduplicated copy of names.
func SortedNames(names []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
