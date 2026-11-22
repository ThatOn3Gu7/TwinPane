package pkgs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
)

func envWith(goos string, root bool, files map[string]string, osRelease string) Env {
	return Env{
		GOOS:     goos,
		Getenv:   func(k string) string { return files[k] },
		LookPath: func(n string) (string, error) { return "/usr/bin/" + n, nil },
		ReadFile: func(p string) ([]byte, error) {
			if p == "/etc/os-release" || p == "/usr/lib/os-release" {
				if osRelease == "" {
					return nil, errors.New("not found")
				}
				return []byte(osRelease), nil
			}
			return nil, errors.New("not found")
		},
		Geteuid: func() int {
			if root {
				return 0
			}
			return 1000
		},
	}
}

func deibanLike() string {
	return "ID=debian\nID_LIKE=debian\nPRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\n"
}

// Detection follows os-release when it can, and the programs otherwise.
func TestDetect(t *testing.T) {
	// A Debian system with apt and sudo.
	sys := Detect(envWith("linux", false, nil, deibanLike()))
	if sys.Manager != DPKG || sys.OSName != "Debian GNU/Linux 12 (bookworm)" {
		t.Fatalf("debian: %+v", sys)
	}
	if sys.Tool != "/usr/bin/apt" || sys.Sudo != "/usr/bin/sudo" {
		t.Fatalf("debian tools: %+v", sys)
	}
	// Root needs no elevation.
	if sys := Detect(envWith("linux", true, nil, deibanLike())); sys.Sudo != "" || !sys.Root {
		t.Fatalf("root: %+v", sys)
	}
	// Arch.
	if sys := Detect(envWith("linux", false, nil, "ID=arch\nPRETTY_NAME=\"Arch Linux\"\n")); sys.Manager != Pacman {
		t.Fatalf("arch: %+v", sys)
	}
	// Fedora.
	if sys := Detect(envWith("linux", false, nil, "ID=fedora\n")); sys.Manager != RPM {
		t.Fatalf("fedora: %+v", sys)
	}
	// Alpine.
	if sys := Detect(envWith("linux", false, nil, "ID=alpine\n")); sys.Manager != APK {
		t.Fatalf("alpine: %+v", sys)
	}
	// Termux wins over Debian: it is a Debian userland with its own pkg.
	tx := envWith("linux", false, map[string]string{"TERMUX_VERSION": "0.118", "PREFIX": "/data/data/com.termux/files/usr"}, deibanLike())
	if sys := Detect(tx); sys.Manager != Termux {
		t.Fatalf("termux: %+v", sys)
	}
	// Windows.
	if sys := Detect(envWith("windows", true, nil, "")); sys.Manager != MSI {
		t.Fatalf("windows: %+v", sys)
	}
	// Nothing known: the reason is a list of what TwinPane looks for.
	noTools := Env{GOOS: "linux", LookPath: func(string) (string, error) { return "", errors.New("no") },
		Getenv: func(string) string { return "" }, ReadFile: func(string) ([]byte, error) { return nil, errors.New("no") },
		Geteuid: func() int { return 1000 }}
	sys = Detect(noTools)
	if sys.Available() || !strings.Contains(sys.Why, "dpkg") || !strings.Contains(sys.Why, "pacman") {
		t.Fatalf("no manager: %+v", sys)
	}
}

// Every manager's command lines for each action.
func TestPlansPerManager(t *testing.T) {
	sys := System{Manager: DPKG, Tool: "/usr/bin/apt", Query: "/usr/bin/dpkg-query", Sudo: "/usr/bin/sudo"}
	cases := []struct {
		name string
		plan Plan
		want string
	}{
		{"install file", PlanFile(sys, Format{Ext: ".deb"}, "/tmp/x.deb"), "sudo /usr/bin/apt install -y /tmp/x.deb"},
		{"install", PlanInstall(sys, []string{"htop", "curl"}), "sudo /usr/bin/apt install -y htop curl"},
		{"remove", PlanRemove(sys, []string{"htop"}), "sudo /usr/bin/apt remove -y htop"},
		{"update", PlanUpdate(sys), "sudo /usr/bin/apt update"},
		{"upgrade", PlanUpgrade(sys), "sudo /usr/bin/apt upgrade -y"},
		{"search", PlanSearch(sys, "htop"), "/usr/bin/apt search htop"},
	}
	for _, c := range cases {
		if got := c.plan.String(sys.Sudo); got != c.want {
			t.Errorf("%s = %q, want %q", c.name, got, c.want)
		}
	}
	// Search and the file listing never need root; the rest does.
	for _, cmd := range PlanInstall(sys, []string{"x"}).Commands {
		if !cmd.NeedsRoot {
			t.Error("installing needs root")
		}
	}
	if PlanSearch(sys, "x").Commands[0].NeedsRoot {
		t.Error("searching needs no root")
	}

	// Arch.
	arch := System{Manager: Pacman, Tool: "/usr/bin/pacman", Query: "/usr/bin/pacman", Sudo: "/usr/bin/sudo"}
	for _, c := range []struct {
		plan Plan
		want string
	}{
		{PlanFile(arch, Format{Ext: ".pkg.tar.zst"}, "/tmp/x.pkg.tar.zst"), "sudo /usr/bin/pacman -U --noconfirm /tmp/x.pkg.tar.zst"},
		{PlanInstall(arch, []string{"vim"}), "sudo /usr/bin/pacman -S --noconfirm vim"},
		{PlanRemove(arch, []string{"vim"}), "sudo /usr/bin/pacman -R --noconfirm vim"},
		{PlanUpgrade(arch), "sudo /usr/bin/pacman -Su --noconfirm"},
	} {
		if got := c.plan.String(arch.Sudo); got != c.want {
			t.Errorf("pacman = %q, want %q", got, c.want)
		}
	}

	// Termux: pkg installs names, dpkg installs files.
	tx := System{Manager: Termux, Tool: "/data/data/com.termux/files/usr/bin/pkg", Query: "/data/data/com.termux/files/usr/bin/dpkg", Sudo: "/data/data/com.termux/files/usr/bin/sudo"}
	if got := PlanInstall(tx, []string{"python"}).String(tx.Sudo); got != "sudo "+tx.Tool+" install -y python" {
		t.Errorf("termux install = %q", got)
	}
	if got := PlanFile(tx, Format{Ext: ".deb"}, "/sdcard/a.deb").String(tx.Sudo); got != "sudo "+tx.Query+" -i /sdcard/a.deb" {
		t.Errorf("termux file = %q", got)
	}

	// Fedora with dnf.
	fed := System{Manager: RPM, Tool: "/usr/bin/dnf", Query: "/usr/bin/rpm", Sudo: "/usr/bin/sudo"}
	if got := PlanFile(fed, Format{Ext: ".rpm"}, "/tmp/x.rpm").String(fed.Sudo); got != "sudo /usr/bin/dnf install -y /tmp/x.rpm" {
		t.Errorf("dnf file = %q", got)
	}
	// Fedora with rpm only.
	plain := System{Manager: RPM, Tool: "/usr/bin/rpm", Query: "/usr/bin/rpm", Sudo: "/usr/bin/sudo"}
	if got := PlanFile(plain, Format{Ext: ".rpm"}, "/tmp/x.rpm").String(plain.Sudo); got != "sudo /usr/bin/rpm -Uvh /tmp/x.rpm" {
		t.Errorf("rpm file = %q", got)
	}

	// Alpine.
	alp := System{Manager: APK, Tool: "/sbin/apk", Query: "/sbin/apk", Sudo: "/sbin/doas"}
	if got := PlanFile(alp, Format{Ext: ".apk"}, "/tmp/x.apk").String(alp.Sudo); got != "doas /sbin/apk add --allow-untrusted /tmp/x.apk" {
		t.Errorf("apk file = %q", got)
	}

	// Windows: msiexec runs the installer, which elevates itself.
	win := System{Manager: MSI, Tool: `C:\Windows\System32\msiexec.exe`, Query: `C:\Windows\System32\msiexec.exe`}
	if got := PlanFile(win, Format{Ext: ".msi"}, `C:\Users\me\Downloads\app.msi`).String(""); !strings.Contains(got, "/i") {
		t.Errorf("msi = %q", got)
	}
}

// Windows has no list of installed programs to remove by name, so the plan is
// empty (and the screen explains) instead of showing a command with a
// placeholder in it.
func TestPlanRemoveOnWindowsIsExplained(t *testing.T) {
	win := System{Manager: MSI, Tool: `C:\Windows\System32\msiexec.exe`, Query: `C:\Windows\System32\msiexec.exe`, Root: true}
	if p := PlanRemove(win, []string{"7zip"}); !p.Empty() {
		t.Fatalf("Windows must not plan a removal from a name: %q", p.String(""))
	}
	if !strings.Contains(MSIUninstallHint, "Settings") {
		t.Errorf("the hint should say where Windows removes programs: %q", MSIUninstallHint)
	}
	if list, err := Installed(context.Background(), win); err != nil || len(list) != 0 {
		t.Errorf("Installed on Windows = %v, %v", list, err)
	}
}

// A package file from another system is refused rather than handed to the
// wrong program.
func TestPlanFileRejectsForeignPackage(t *testing.T) {
	sys := System{Manager: DPKG, Tool: "/usr/bin/apt", Query: "/usr/bin/dpkg-query"}
	if p := PlanFile(sys, Format{Ext: ".rpm"}, "/tmp/x.rpm"); !p.Empty() {
		t.Fatalf("a .rpm must not be installed by dpkg: %v", p.String(""))
	}
	f, ok := FormatOf("app.deb")
	if !ok || f.Ext != ".deb" {
		t.Fatalf("FormatOf = %+v %v", f, ok)
	}
	for _, ok := range []string{"x.deb", "a.rpm", "b.pkg.tar.zst", "c.AppImage", "d.msi", "e.exe"} {
		if _, found := FormatOf(ok); !found {
			t.Errorf("%q should be recognised", ok)
		}
	}
	for _, no := range []string{"x.zip", "deb", ".deb", "a.AppImage.txt"} {
		if f, found := FormatOf(no); found {
			t.Errorf("%q should not be recognised (%+v)", no, f)
		}
	}
}

// Names typed by the user are checked before they reach a manager.
func TestValidName(t *testing.T) {
	for _, ok := range []string{"htop", "python3.12", "libssl-dev", "g++", "a_b", "nodejs"} {
		if err := ValidName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-rf", "--force", "a b", "a;b", "$(x)", "a`b`"} {
		if err := ValidName(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
	if got := SplitNames("htop, curl  vim\n"); strings.Join(got, "|") != "htop|curl|vim" {
		t.Errorf("SplitNames = %v", got)
	}
}

// Installed parses each manager's listing.
func TestParseInstalled(t *testing.T) {
	dpkg := parseInstalled(DPKG, "bash\t5.2.15-2+b2\t1674\ncurl\t7.88.1-10\t512\nwarning: nonsense\n")
	if len(dpkg) != 2 || dpkg[0].Name != "bash" || dpkg[0].Version != "5.2.15-2+b2" || dpkg[0].Size != 1674*1024 {
		t.Fatalf("dpkg = %+v", dpkg)
	}
	pac := parseInstalled(Pacman, "bash 5.2.026-1\ncurl 8.7.1-1\n")
	if len(pac) != 2 || pac[1].Name != "curl" || pac[1].Version != "8.7.1-1" {
		t.Fatalf("pacman = %+v", pac)
	}
	rpm := parseInstalled(RPM, "bash\t5.2.26-4\t7705000\n")
	if len(rpm) != 1 || rpm[0].Size != 7705000 {
		t.Fatalf("rpm = %+v", rpm)
	}
	apk := parseInstalled(APK, "busybox-1.36.1-r5 description:\nmusl-1.2.4-r2 description:\n")
	if len(apk) != 2 || apk[0].Name != "busybox" || apk[0].Version != "1.36.1-r5" || apk[1].Name != "musl" {
		t.Fatalf("apk = %+v", apk)
	}
	if s, v := splitAlpineName("zlib"); s != "zlib" || v != "" {
		t.Fatalf("splitAlpineName(zlib) = %q %q", s, v)
	}
}

// fakeManager writes a shell script that plays a package manager: it prints
// what it was asked to do and exits with the code given.
func fakeManager(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A plan runs every command in order and keeps a transcript.
func TestRunTranscript(t *testing.T) {
	dir := t.TempDir()
	tool := fakeManager(t, dir, "apt", "echo \"apt $*\"; exit 0\n")
	sudo := fakeManager(t, dir, "sudo", "echo \"sudo would run: $*\"; exit 0\n")
	sys := System{Manager: DPKG, Tool: tool, Sudo: sudo}
	plan := PlanInstall(sys, []string{"htop"})
	var steps []string
	res := Run(context.Background(), sys, plan, ops.Hooks{Progress: func(p ops.Progress) {
		if p.Current != "" && (len(steps) == 0 || steps[len(steps)-1] != p.Current) {
			steps = append(steps, p.Current)
		}
	}})
	if !res.OK() {
		t.Fatalf("Run: %v", res.Err)
	}
	if !strings.Contains(res.Output, "sudo would run: "+tool+" install -y htop") {
		t.Fatalf("the plan did not go through sudo: %q", res.Output)
	}
	if !strings.Contains(res.Output, "$ ") {
		t.Fatalf("the transcript does not name the command: %q", res.Output)
	}
	if res.Summary() != "Package action finished" {
		t.Fatalf("summary = %q", res.Summary())
	}
}

// A failing command stops the plan, and its own error line reaches the
// summary.
func TestRunStopsAtFailure(t *testing.T) {
	dir := t.TempDir()
	tool := fakeManager(t, dir, "apt", "echo 'E: Unable to locate package nope' >&2; exit 100\n")
	sys := System{Manager: DPKG, Tool: tool}
	res := Run(context.Background(), sys, PlanInstall(sys, []string{"nope"}), ops.Hooks{})
	if res.OK() || res.Code != 100 {
		t.Fatalf("Run = %+v", res)
	}
	if !strings.Contains(res.Summary(), "Unable to locate package nope") {
		t.Fatalf("summary = %q", res.Summary())
	}
	if len(res.Steps) != 1 {
		t.Fatalf("steps = %+v", res.Steps)
	}
}

// Cancelling kills the manager and says so.
func TestRunCancel(t *testing.T) {
	dir := t.TempDir()
	tool := fakeManager(t, dir, "apt", "sleep 30\n")
	sys := System{Manager: DPKG, Tool: tool}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	start := time.Now()
	res := Run(ctx, sys, PlanInstall(sys, []string{"x"}), ops.Hooks{})
	if time.Since(start) > 5*time.Second {
		t.Fatal("cancel took too long")
	}
	if !res.Canceled {
		t.Fatalf("Run = %+v", res)
	}
	if !strings.Contains(res.Summary(), "cancelled") {
		t.Fatalf("summary = %q", res.Summary())
	}
}

// A system without a manager plans nothing, and the result says why.
func TestNoManager(t *testing.T) {
	sys := System{Why: "no known package manager was found"}
	if p := PlanInstall(sys, []string{"x"}); !p.Empty() {
		t.Fatal("an unavailable system must plan nothing")
	}
	res := Run(context.Background(), sys, Plan{}, ops.Hooks{})
	if res.OK() || !strings.Contains(res.Summary(), "nothing to do") {
		t.Fatalf("Run on an empty plan = %+v", res)
	}
	if _, err := Installed(context.Background(), sys); err == nil {
		t.Fatal("Installed must fail without a manager")
	}
}
