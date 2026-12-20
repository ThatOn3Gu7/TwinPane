package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Locked (password-protected) archives: TwinPane asks for the password
// instead of failing silently, rejects a wrong one and retries, and keeps
// the password in memory for the session only.
//
// testdata/locked.zip is a ZipCrypto ZIP with a.txt ("alpha") and b.txt
// ("beta"), password "locked". Recreate it with:
//
//	zip -q -P locked locked.zip a.txt b.txt

func lockedZipFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "locked.zip"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func placeLockedZip(t *testing.T, env *opsEnv) string {
	t.Helper()
	p := filepath.Join(env.src, "locked.zip")
	if err := os.WriteFile(p, lockedZipFixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExtractLockedZipAsksForPassword(t *testing.T) {
	h, env := newOpsApp(t, nil, nil)
	src := placeLockedZip(t, env)

	h.press("ctrl+l")
	h.focus("locked.zip")
	h.press("x")
	h.waitDialog(dlgExtract)
	h.press("enter") // start: the archive is locked, so nothing is written yet
	h.waitDialog(dlgPassword)
	if h.a.dialog.input == nil || !h.a.dialog.input.masked {
		t.Fatalf("the password must be typed into a masked field")
	}
	if h.a.dialog.inputLabel != "Password:" {
		t.Fatalf("label: %q", h.a.dialog.inputLabel)
	}
	if got := h.a.dialog.input.Value(); got != "" {
		t.Fatalf("the field starts empty, has %q", got)
	}

	// A wrong password is rejected and asked for again — the extraction has
	// written nothing in the meantime.
	h.typeText("nope", false)
	if got := h.a.dialog.input.Value(); got != "nope" {
		t.Fatalf("typed: %q", got)
	}
	h.press("enter")
	h.waitDialog(dlgPassword)
	if len(h.a.dialog.body) < 2 || !strings.Contains(h.a.dialog.body[1].text, "rejected") {
		t.Fatalf("body: %+v", h.a.dialog.body)
	}
	if _, err := os.Stat(filepath.Join(env.src, "locked")); !os.IsNotExist(err) {
		t.Fatalf("a wrong password may not create the destination: %v", err)
	}

	// The right one runs the very same extraction again.
	h.typeText("locked", false)
	h.press("enter")
	h.idle()
	for _, n := range []string{"a.txt", "b.txt"} {
		b, err := os.ReadFile(filepath.Join(env.src, "locked", n))
		if err != nil {
			t.Fatalf("%s: %v (status %q)", n, err, h.status())
		}
		if want := map[string]string{"a.txt": "alpha\n", "b.txt": "beta\n"}[n]; string(b) != want {
			t.Errorf("%s = %q, want %q", n, b, want)
		}
	}
	if !strings.Contains(h.reported(), "Extracted 2 files") {
		t.Fatalf("report: %q", h.reported())
	}
	// The password is remembered for this session, keyed by the archive.
	if got := h.a.arcPass[src]; got != "locked" {
		t.Fatalf("session password: %q", got)
	}
}

func TestExtractLockedZipEscGivesUp(t *testing.T) {
	h, env := newOpsApp(t, nil, nil)
	placeLockedZip(t, env)

	h.press("ctrl+l")
	h.focus("locked.zip")
	h.press("x", "enter")
	h.waitDialog(dlgPassword)
	// Esc gives up: no password, so the open entries (there are none here)
	// are extracted and the locked ones are reported — and nothing asks
	// again.
	h.press("esc")
	h.idle()
	if h.dialogKind(dlgPassword) {
		t.Fatal("giving up must not ask for a password again")
	}
	if strings.Contains(h.reported(), "Extracted 2 files") {
		t.Fatalf("nothing may be extracted without the password: %q", h.reported())
	}
}

func TestViewLockedEntryAsksForPassword(t *testing.T) {
	h, env := newOpsApp(t, nil, nil)
	src := placeLockedZip(t, env)

	h.press("ctrl+l")
	h.focus("locked.zip")
	h.press("enter") // browse the archive
	// The note is long, so it is shown as a pop-up instead of the row; both
	// carry the same sentence.
	if got := h.status() + h.reported(); !strings.Contains(got, "locked (TwinPane asks for the password") {
		t.Fatalf("the panel must say the entries are locked: %q", got)
	}
	h.focus("a.txt")
	h.press("v")
	h.waitDialog(dlgPassword)
	if h.a.dialog.input == nil || !h.a.dialog.input.masked {
		t.Fatal("the password must be typed into a masked field")
	}
	if !strings.Contains(h.a.dialog.title, "locked.zip") {
		t.Fatalf("title: %q", h.a.dialog.title)
	}

	// A wrong password closes nothing useful: it is rejected and asked for
	// again, and the password is forgotten.
	h.typeText("nope", false)
	h.press("enter")
	h.waitDialog(dlgPassword)
	if len(h.a.dialog.body) < 2 || !strings.Contains(h.a.dialog.body[1].text, "rejected") {
		t.Fatalf("body: %+v", h.a.dialog.body)
	}
	if _, ok := h.a.arcPass[src]; ok {
		t.Fatal("a rejected password must be forgotten")
	}

	h.typeText("locked", false)
	h.press("enter")
	h.until("viewer", func() bool { return h.a.viewer != nil && !h.a.viewer.loading })
	if h.a.viewer == nil || h.a.viewer.err != nil {
		t.Fatalf("viewer: %v", h.a.viewer.err)
	}
	if !strings.Contains(h.view(), "alpha") {
		t.Fatalf("view: %q", h.view())
	}
	if got := h.a.arcPass[src]; got != "locked" {
		t.Fatalf("session password: %q", got)
	}
}

func TestViewLockedEntryWithoutPasswordAsks(t *testing.T) {
	// The prompt appears before anything is read: the index already knows
	// the entry is encrypted, so the viewer never opens on an error.
	h, env := newOpsApp(t, nil, nil)
	placeLockedZip(t, env)

	h.press("ctrl+l")
	h.focus("locked.zip")
	h.press("enter")
	h.focus("b.txt")
	h.press("v")
	h.waitDialog(dlgPassword)
	if h.a.viewer != nil {
		t.Fatal("the viewer must not open before the password is known")
	}
	// Esc leaves everything as it was: no viewer, no password, no task.
	h.press("esc")
	if h.a.viewer != nil || h.a.dialog != nil {
		t.Fatalf("viewer=%v dialog=%v", h.a.viewer, h.a.dialog)
	}
	if len(h.a.arcPass) != 0 {
		t.Fatalf("passwords kept: %+v", h.a.arcPass)
	}
}
