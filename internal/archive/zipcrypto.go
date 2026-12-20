package archive

import (
	"archive/zip"
	"compress/flate"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"os"
	"time"
)

// Traditional PKWARE ZIP encryption (APPNOTE 6.x, "ZipCrypto"): a stream
// cipher whose three keys are seeded from the password. TwinPane decrypts it
// itself, so a locked ZIP opens, views and extracts with no external tool
// installed. WinZip AES (method 99) is not implemented here and falls back
// to 7-Zip (see ExtractAny).

// zipCryptoHeaderLen is the size of the encryption header stored in front of
// an encrypted entry's data.
const zipCryptoHeaderLen = 12

// zipMethodAES is WinZip's AES method (AE-1 and AE-2).
const zipMethodAES = 99

// zipCrypto is the APPNOTE 6.x "ZipCrypto" keystream generator.
type zipCrypto struct{ k0, k1, k2 uint32 }

// newZipCrypto seeds the keys from the password (each byte is folded in
// with update, exactly as the format specifies).
func newZipCrypto(password string) *zipCrypto {
	z := &zipCrypto{k0: 0x12345678, k1: 0x23456789, k2: 0x34567890}
	for _, b := range []byte(password) {
		z.update(b)
	}
	return z
}

// crc32Byte is the format's CRC32(crc, byte): the plain table step with no
// initial or final inversion (which is what hash/crc32.Update does, so it
// cannot be used here).
func crc32Byte(crc uint32, b byte) uint32 {
	return crc32.IEEETable[byte(crc)^b] ^ (crc >> 8)
}

// update folds one byte into the three keys, exactly as APPNOTE 6.x defines
// it for ZipCrypto.
func (z *zipCrypto) update(b byte) {
	z.k0 = crc32Byte(z.k0, b)
	z.k1 = (z.k1+uint32(z.k0&0xff))*134775813 + 1
	z.k2 = crc32Byte(z.k2, byte(z.k1>>24))
}

// decryptByte is the next keystream byte.
func (z *zipCrypto) decryptByte() byte {
	t := uint16(z.k2 | 2)
	return byte((t * (t ^ 1)) >> 8)
}

// decrypt xores p with the keystream in place, feeding every *plaintext*
// byte back into the keys — decryption and encryption are the same step.
func (z *zipCrypto) decrypt(p []byte) {
	for i, c := range p {
		plain := c ^ z.decryptByte()
		p[i] = plain
		z.update(plain)
	}
}

// checkBytes are the values the last byte of the 12-byte header may decrypt
// to: the high byte of the entry's CRC, and the high byte of its MS-DOS
// modification time (the CRC is unknown when a producer streams the file and
// sets bit 3). Producers differ, so a correct password is accepted if the
// byte matches either; a wrong password matches one with probability 2/256
// and is then caught by the CRC check on the data itself.
func checkBytes(f *zip.File) []byte {
	return []byte{byte(f.CRC32 >> 24), dosTimeHighByte(f.Modified)}
}

// openZipCrypto opens the data of the encrypted entry f, whose stored bytes
// start at off in the archive at path. The offset comes from f.DataOffset,
// which reads the local header through the zip reader it was found in — so
// call it while that reader is still open. When headerOnly is set, only the
// encryption header is checked (the password gate) and a nil reader is
// returned.
func openZipCrypto(path string, off int64, f *zip.File, password string, headerOnly bool) (io.ReadCloser, error) {
	switch f.Method {
	case zip.Store, zip.Deflate:
	case zipMethodAES:
		// WinZip AES: PBKDF2, HMAC-SHA1 and AES-CTR — 7-Zip reads it.
		return nil, ErrNeeds7zip
	default:
		return nil, ErrUnsupported
	}
	if password == "" {
		return nil, ErrEncrypted
	}
	stored := int64(f.CompressedSize64)
	if stored < zipCryptoHeaderLen {
		return nil, ErrEncrypted // truncated or not really encrypted
	}
	src, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (io.ReadCloser, error) {
		src.Close()
		return nil, err
	}
	sr := io.NewSectionReader(src, off, stored)
	hdr := make([]byte, zipCryptoHeaderLen)
	if _, err := io.ReadFull(sr, hdr); err != nil {
		return fail(err)
	}
	z := newZipCrypto(password)
	z.decrypt(hdr)
	want := checkBytes(f)
	if got := hdr[zipCryptoHeaderLen-1]; got != want[0] && got != want[1] {
		return fail(ErrPassword)
	}
	if headerOnly {
		src.Close()
		return nil, nil
	}
	// The remaining stored bytes are the ciphertext: decrypt it on the fly
	// and hand the plaintext to the entry's decompressor.
	var dec io.Reader = &zipCryptoStream{r: sr, z: z}
	var closer io.Closer
	if f.Method == zip.Deflate {
		fr := flate.NewReader(dec)
		dec, closer = fr, fr
	}
	return &zipEntryReader{
		dec:     dec,
		closer:  closer,
		src:     src,
		hash:    crc32.New(crc32.IEEETable),
		wantCRC: f.CRC32,
		wantN:   int64(f.UncompressedSize64),
	}, nil
}

// zipCryptoStream is the ciphertext reader: every byte read is decrypted
// with the running keys.
type zipCryptoStream struct {
	r io.Reader
	z *zipCrypto
}

func (s *zipCryptoStream) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.z.decrypt(p[:n])
	}
	return n, err
}

// zipEntryReader verifies a decrypted entry as it is read: the uncompressed
// size and the CRC-32 have to match the central directory. On an encrypted
// entry a mismatch means the password was wrong (or the archive is damaged),
// and the read fails instead of returning corrupt data.
type zipEntryReader struct {
	dec     io.Reader
	closer  io.Closer // the flate reader, if any
	src     io.Closer // the archive file
	hash    hash.Hash32
	n       int64
	wantCRC uint32
	wantN   int64
}

func (r *zipEntryReader) Read(p []byte) (int, error) {
	n, err := r.dec.Read(p)
	if n > 0 {
		r.hash.Write(p[:n])
		r.n += int64(n)
	}
	if err == io.EOF && (r.n != r.wantN || r.hash.Sum32() != r.wantCRC) {
		return n, ErrPassword
	}
	return n, err
}

func (r *zipEntryReader) Close() error {
	err := r.src.Close()
	if r.closer != nil {
		if e := r.closer.Close(); err == nil {
			err = e
		}
	}
	return err
}

// PasswordProblem reports whether err means "this archive wants a password"
// or "that password was wrong", so the caller can ask for one instead of
// reporting a failure. The producers wrap both sentinels with context, so
// they are matched with errors.Is.
func PasswordProblem(err error) bool {
	return errors.Is(err, ErrEncrypted) || errors.Is(err, ErrPassword)
}

// dosTimeHighByte is the high byte of an MS-DOS time, which is what the
// encryption header carries as its check byte when the producer streams the
// file (bit 3 set) and does not know the CRC yet.
func dosTimeHighByte(t time.Time) byte {
	u := t.UTC()
	return byte(uint16(u.Hour()<<11|u.Minute()<<5|u.Second()/2) >> 8)
}

// zipPasswordGate runs before an extraction writes anything: if the
// selection contains an encrypted entry, a password must be present and it
// must open the archive. Only the first encrypted entry is checked (ZipCrypto
// passwords are per archive in practice) and only its 12-byte header is read,
// so the gate costs almost nothing. A missing password reports ErrEncrypted
// and a wrong one ErrPassword — both before the destination folder exists.
func zipPasswordGate(req ExtractRequest, byRaw map[string]*zip.File, todo []*Entry) error {
	for _, e := range todo {
		if e.IsDir || e.Symlink || !e.Encrypted {
			continue
		}
		f := byRaw[e.raw]
		if f == nil {
			continue
		}
		off, err := f.DataOffset()
		if err != nil {
			return fmt.Errorf("%s: %w", e.Inner, err)
		}
		if _, err := openZipCrypto(req.Archive, off, f, req.Password, true); err != nil {
			return fmt.Errorf("%s: %w", e.Inner, err)
		}
		return nil
	}
	return nil
}
