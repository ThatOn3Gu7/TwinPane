package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ThatOn3Gu7/TwinPane/internal/ops"
)

// makeLockedZip builds a real ZipCrypto-encrypted ZIP by hand: the entries
// are stored, each one encrypted with the password (APPNOTE 6.x). Writing
// the format out here — instead of using the decryptor's own code — keeps the
// round-trip test honest.
// plain lists the names that are written without encryption, so a mixed
// archive (some files locked, some open) can be built too.
func makeLockedZip(t *testing.T, password string, files map[string]string, plain ...string) string {
	t.Helper()
	isPlain := map[string]bool{}
	for _, n := range plain {
		isPlain[n] = true
	}
	var buf bytes.Buffer
	type rec struct {
		name  string
		crc   uint32
		off   uint32
		size  uint32
		flags uint16
	}
	var recs []rec
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	// stable order for reproducible archives
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, name := range names {
		body := []byte(files[name])
		crc := crc32.ChecksumIEEE(body)
		data, flags := body, uint16(0)
		if !isPlain[name] {
			data, flags = encryptZipCrypto(password, body, byte(crc>>24)), 0x0001
		}
		off := uint32(buf.Len())
		h := make([]byte, 30)
		binary.LittleEndian.PutUint32(h[0:], 0x04034b50)
		binary.LittleEndian.PutUint16(h[4:], 20) // version needed
		binary.LittleEndian.PutUint16(h[6:], flags)
		binary.LittleEndian.PutUint16(h[8:], 0) // stored
		binary.LittleEndian.PutUint32(h[14:], crc)
		binary.LittleEndian.PutUint32(h[18:], uint32(len(data)))
		binary.LittleEndian.PutUint32(h[22:], uint32(len(body)))
		binary.LittleEndian.PutUint16(h[26:], uint16(len(name)))
		buf.Write(h)
		buf.WriteString(name)
		buf.Write(data)
		recs = append(recs, rec{name: name, crc: crc, off: off, size: uint32(len(body)), flags: flags})
	}
	cdStart := uint32(buf.Len())
	for _, r := range recs {
		h := make([]byte, 46)
		binary.LittleEndian.PutUint32(h[0:], 0x02014b50)
		binary.LittleEndian.PutUint16(h[4:], 20)
		binary.LittleEndian.PutUint16(h[6:], 20)
		binary.LittleEndian.PutUint16(h[8:], r.flags)
		binary.LittleEndian.PutUint16(h[10:], 0)
		binary.LittleEndian.PutUint32(h[16:], r.crc)
		stored := r.size
		if r.flags&0x1 != 0 {
			stored += zipCryptoHeaderLen
		}
		binary.LittleEndian.PutUint32(h[20:], stored)
		binary.LittleEndian.PutUint32(h[24:], r.size)
		binary.LittleEndian.PutUint16(h[28:], uint16(len(r.name)))
		binary.LittleEndian.PutUint32(h[42:], r.off)
		buf.Write(h)
		buf.WriteString(r.name)
	}
	cdSize := uint32(buf.Len()) - cdStart
	e := make([]byte, 22)
	binary.LittleEndian.PutUint32(e[0:], 0x06054b50)
	binary.LittleEndian.PutUint16(e[8:], uint16(len(recs)))
	binary.LittleEndian.PutUint16(e[10:], uint16(len(recs)))
	binary.LittleEndian.PutUint32(e[12:], cdSize)
	binary.LittleEndian.PutUint32(e[16:], cdStart)
	buf.Write(e)

	p := filepath.Join(t.TempDir(), "locked.zip")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// encryptZipCrypto is the other half of the format: it encrypts body with
// password and returns the 12-byte header plus the stored data. check is the
// byte the header must decrypt back to (the high byte of the CRC).
func encryptZipCrypto(password string, body []byte, check byte) []byte {
	z := newZipCrypto(password)
	hdr := make([]byte, zipCryptoHeaderLen)
	for i := 0; i < len(hdr)-1; i++ {
		hdr[i] = byte(i * 37) // any non-secret filler
	}
	hdr[len(hdr)-1] = check
	for i := range hdr {
		plain := hdr[i] // the keys are fed the plaintext, never the cipher
		hdr[i] ^= z.decryptByte()
		z.update(plain)
	}
	out := append(hdr, body...)
	for i := zipCryptoHeaderLen; i < len(out); i++ {
		plain := out[i]
		out[i] ^= z.decryptByte()
		z.update(plain)
	}
	return out
}

func TestOpenEncryptedEntry(t *testing.T) {
	files := map[string]string{"a.txt": "alpha", "b.txt": "beta beta", "dir/c.txt": "gamma"}
	p := makeLockedZip(t, "secret", files)

	a, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if a.Encrypted != len(files) {
		t.Fatalf("encrypted count: %d", a.Encrypted)
	}
	for name, want := range files {
		if _, _, err := a.OpenEntry(name, ""); !errors.Is(err, ErrEncrypted) {
			t.Errorf("%s without password: %v", name, err)
		}
		if _, _, err := a.OpenEntry(name, "wrong"); !errors.Is(err, ErrPassword) {
			t.Errorf("%s with a wrong password: %v", name, err)
		}
		rc, e, err := a.OpenEntry(name, "secret")
		if err != nil {
			t.Fatalf("%s with the password: %v", name, err)
		}
		got, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("%s read: %v", name, err)
		}
		if string(got) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
		if e == nil || e.Inner != name {
			t.Errorf("%s entry: %+v", name, e)
		}
	}
	// The password is checked per entry: a broken one fails the same way on
	// every entry, and a damaged stream must never return partial data.
	rc, _, err := a.OpenEntry("a.txt", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(rc); err != nil {
		t.Fatalf("damaged read: %v", err)
	}
	rc.Close()
}

func TestExtractLockedZip(t *testing.T) {
	files := map[string]string{"a.txt": "alpha", "dir/b.txt": "beta"}
	t.Run("with the password", func(t *testing.T) {
		p := makeLockedZip(t, "locked", files)
		dest := filepath.Join(t.TempDir(), "out")
		res := Extract(context.Background(), ExtractRequest{
			Archive: p, DestDir: dest, Password: "locked", RequirePassword: true,
		}, ops.Hooks{})
		if !res.OK() {
			t.Fatalf("extract: %+v", res)
		}
		for name, want := range files {
			got, err := os.ReadFile(filepath.Join(dest, name))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if string(got) != want {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
		}
	})
	// A missing or wrong password fails before the destination folder is
	// created, so the caller can prompt and run the very same extraction
	// again without cleaning up anything.
	for _, tc := range []struct {
		name, password string
		want           error
	}{
		{"no password", "", ErrEncrypted},
		{"wrong password", "nope", ErrPassword},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := makeLockedZip(t, "locked", files)
			dest := filepath.Join(t.TempDir(), "out")
			res := Extract(context.Background(), ExtractRequest{
				Archive: p, DestDir: dest, Password: tc.password, RequirePassword: true,
			}, ops.Hooks{})
			if !errors.Is(res.Fatal, tc.want) {
				t.Fatalf("fatal = %v, want %v", res.Fatal, tc.want)
			}
			if res.Files != 0 {
				t.Fatalf("extracted %d files", res.Files)
			}
			if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("destination was created: %v", err)
			}
		})
	}
	t.Run("without the gate", func(t *testing.T) {
		// Callers that cannot prompt keep the old behaviour: the unlocked
		// entries are written and the locked ones are reported.
		p := makeLockedZip(t, "locked", map[string]string{"a.txt": "alpha", "plain.txt": "plain"}, "plain.txt")
		dest := filepath.Join(t.TempDir(), "out")
		res := Extract(context.Background(), ExtractRequest{Archive: p, DestDir: dest}, ops.Hooks{})
		if res.Fatal != nil {
			t.Fatalf("fatal: %v", res.Fatal)
		}
		if res.Files != 1 || len(res.Errors) != 1 {
			t.Fatalf("result: %+v", res)
		}
		if !errors.Is(res.Errors[0].Err, ErrEncrypted) {
			t.Fatalf("error: %v", res.Errors[0].Err)
		}
		if _, err := os.Stat(filepath.Join(dest, "plain.txt")); err != nil {
			t.Fatalf("plain.txt: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dest, "a.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a.txt was written")
		}
	})
}

// TestLockedZipWithZipTool checks the decryptor against a real producer:
// Info-ZIP's `zip -P`, which is how most locked ZIPs are made.
func TestLockedZipWithZipTool(t *testing.T) {
	zipBin, err := exec.LookPath("zip")
	if err != nil {
		if os.Getenv("TWINPANE_REQUIRE_TOOLS") != "" {
			t.Fatal("zip is not installed, and TWINPANE_REQUIRE_TOOLS is set")
		}
		t.Skip("the zip tool is not installed")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(src, []byte("interop payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.zip")
	cmd := exec.Command(zipBin, "-q", "-P", "locked", out, "a.txt")
	cmd.Dir = dir
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("zip: %v: %s", err, b)
	}

	a, err := Open(out)
	if err != nil {
		t.Fatal(err)
	}
	if a.Encrypted != 1 {
		t.Fatalf("encrypted count: %d", a.Encrypted)
	}
	if _, _, err := a.OpenEntry("a.txt", ""); !errors.Is(err, ErrEncrypted) {
		t.Fatalf("no password: %v", err)
	}
	if _, _, err := a.OpenEntry("a.txt", "wrong"); !errors.Is(err, ErrPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	rc, _, err := a.OpenEntry("a.txt", "locked")
	if err != nil {
		t.Fatalf("right password: %v", err)
	}
	got, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "interop payload\n" {
		t.Fatalf("content: %q", got)
	}

	dest := filepath.Join(dir, "out")
	res := Extract(context.Background(), ExtractRequest{
		Archive: out, DestDir: dest, Password: "locked", RequirePassword: true,
	}, ops.Hooks{})
	if !res.OK() {
		t.Fatalf("extract: %+v", res)
	}
	b, err := os.ReadFile(filepath.Join(dest, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "interop payload\n" {
		t.Fatalf("extracted: %q", b)
	}
}

func TestAESZipNeeds7Zip(t *testing.T) {
	// WinZip AES (method 99) is not decrypted here: TwinPane hands it to
	// 7-Zip, and says so whether or not a password is known.
	body := []byte("aes")
	h := &zip.FileHeader{Name: "a.txt", Method: zipMethodAES, Flags: 0x1,
		CRC32: crc32.ChecksumIEEE(body), CompressedSize64: uint64(len(body)), UncompressedSize64: uint64(len(body))}
	p := makeZip(t, t.TempDir(), "aes.zip", []zent{{raw: h, rawBody: body}})
	a, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, pw := range []string{"", "secret"} {
		if _, _, err := a.OpenEntry("a.txt", pw); !errors.Is(err, ErrNeeds7zip) {
			t.Errorf("password %q: %v", pw, err)
		}
	}
}

func TestPasswordProblem(t *testing.T) {
	for _, err := range []error{ErrEncrypted, ErrPassword} {
		if !PasswordProblem(err) {
			t.Errorf("%v", err)
		}
	}
	if PasswordProblem(ErrNotFound) || PasswordProblem(nil) {
		t.Error("false positive")
	}
	if !strings.Contains(ErrEncrypted.Error(), "password-protected") {
		t.Errorf("message: %v", ErrEncrypted)
	}
}

func TestWithPasswordSwitch(t *testing.T) {
	// 7-Zip takes the password attached to -p, and the archive path last.
	got := withPassword([]string{"x", "-y"}, "secret", "/a.7z")
	want := []string{"x", "-y", "-psecret", "--", "/a.7z"}
	if len(got) != len(want) {
		t.Fatalf("%q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%q != %q", got, want)
		}
	}
	// Without a password no -p is passed at all: 7-Zip then fails instead
	// of prompting, and that failure is turned into ErrEncrypted.
	got = withPassword([]string{"l", "-slt"}, "", "/a.7z")
	want = []string{"l", "-slt", "--", "/a.7z"}
	if len(got) != len(want) {
		t.Fatalf("%q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%q != %q", got, want)
		}
	}
}

func TestExplain7zPasswords(t *testing.T) {
	info := Info{Format: Format7z}
	// What p7zip and 7-Zip write to stderr when a locked archive is opened
	// with the wrong password — or with none at all (its stdin is closed).
	stderr := "ERROR: Data Error in encrypted file. Wrong password? : x.txt"

	err := explain7z(info, 2, stderr, "")
	if !errors.Is(err, ErrEncrypted) || !PasswordProblem(err) {
		t.Fatalf("no password: %v", err)
	}
	err = explain7z(info, 2, stderr, "nope")
	if !errors.Is(err, ErrPassword) || !PasswordProblem(err) {
		t.Fatalf("wrong password: %v", err)
	}
	if !strings.Contains(err.Error(), "nothing was extracted") {
		t.Fatalf("the message must say nothing was extracted: %v", err)
	}
	// Other failures are not password problems.
	err = explain7z(info, 2, "ERROR: Can not open the file as archive", "")
	if PasswordProblem(err) {
		t.Fatalf("not a password problem: %v", err)
	}
}

func TestZipHasAES(t *testing.T) {
	dir := t.TempDir()
	plain := makeZip(t, dir, "plain.zip", []zent{{name: "a.txt", body: "hi"}})
	if has, err := zipHasAES(ExtractRequest{Archive: plain}); err != nil || has {
		t.Fatalf("plain zip: %v %v", has, err)
	}
	body := []byte("aes")
	h := &zip.FileHeader{Name: "a.txt", Method: zipMethodAES, Flags: 0x1,
		CRC32: crc32.ChecksumIEEE(body), CompressedSize64: uint64(len(body)), UncompressedSize64: uint64(len(body))}
	aes := makeZip(t, dir, "aes.zip", []zent{{raw: h, rawBody: body}})
	if has, err := zipHasAES(ExtractRequest{Archive: aes}); err != nil || !has {
		t.Fatalf("aes zip: %v %v", has, err)
	}
	// A selected member outside the archive changes nothing: the walk just
	// does not find it, and the archive is reported as it is.
	if has, err := zipHasAES(ExtractRequest{Archive: aes, Members: []string{"missing"}}); err != nil || has {
		t.Fatalf("missing member: %v %v", has, err)
	}
}
