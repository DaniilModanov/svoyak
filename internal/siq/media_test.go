package siq

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"hash/crc32"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

const mediaName = "Video/v.mp4"

// mediaArchive builds an archive with one media entry. raw is written as is,
// so h may lie about it.
func mediaArchive(t *testing.T, h *zip.FileHeader, raw []byte) *Archive {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	c, err := zw.Create(contentName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(c, tinyContent); err != nil {
		t.Fatal(err)
	}
	h.Name = mediaName
	w, err := zw.CreateRaw(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	a, err := Read(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// header describes data packed into raw with this method.
func header(method uint16, data, raw []byte) *zip.FileHeader {
	return &zip.FileHeader{
		Method: method, CRC32: crc32.ChecksumIEEE(data),
		CompressedSize64: uint64(len(raw)), UncompressedSize64: uint64(len(data)),
	}
}

func deflate(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	r, err := zr.File[0].OpenRaw()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func openMedia(ctx context.Context, t *testing.T, a *Archive) io.ReadSeekCloser {
	t.Helper()
	r, err := a.MediaReader(ctx, mediaName, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Logf("close: %v", err) // expected for broken entries: flate repeats its read error
		}
	})
	return r
}

// TestMediaReaderSeeks: iotest.TestReader checks the io.Reader and io.Seeker
// contracts, seeks back and forth included.
func TestMediaReaderSeeks(t *testing.T) {
	t.Parallel()
	data := []byte(strings.Repeat("Своя игра. ", 500))
	packed := deflate(t, data)
	for name, a := range map[string]*Archive{
		"stored":   mediaArchive(t, header(zip.Store, data, data), data),
		"deflated": mediaArchive(t, header(zip.Deflate, data, packed), packed),
	} {
		r := openMedia(t.Context(), t, a)
		if err := iotest.TestReader(r, data); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := r.Seek(-1, io.SeekStart); err == nil {
			t.Errorf("%s: seek before the start succeeded", name)
		}
		if _, err := r.Seek(0, 42); err == nil {
			t.Errorf("%s: seek with a bad whence succeeded", name)
		}
	}
}

// TestMediaReaderStopsWhenCancelled: a seek in a compressed file is work that
// a gone client must not keep the server doing.
func TestMediaReaderStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	data := make([]byte, 4*skipChunk)
	packed := deflate(t, data)
	ctx, cancel := context.WithCancel(t.Context())
	r := openMedia(ctx, t, mediaArchive(t, header(zip.Deflate, data, packed), packed))
	if _, err := r.Seek(-1, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := r.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Errorf("read after cancel: err = %v, want context.Canceled", err)
	}
}

// TestMediaReaderTakesTurns: a seek asks for a turn for every piece and ends
// each before the next, while plain reading needs none.
func TestMediaReaderTakesTurns(t *testing.T) {
	t.Parallel()
	const pieces = 3
	data := make([]byte, pieces*skipChunk+1)
	packed := deflate(t, data)
	var taken, held int
	turn := func(context.Context) (func(), error) {
		taken++
		held++
		if held > 1 {
			t.Error("a new turn started before the last one ended")
		}
		return func() { held-- }, nil
	}
	r, err := mediaArchive(t, header(zip.Deflate, data, packed), packed).MediaReader(t.Context(), mediaName, turn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(io.Discard, r); err != nil {
		t.Fatal(err)
	}
	if taken != 0 {
		t.Errorf("reading in order took %d turns", taken)
	}
	if _, err = r.Seek(-1, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Seek(pieces*skipChunk, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if n, readErr := r.Read(make([]byte, 1)); n != 1 {
		t.Fatalf("last byte: n = %d, err = %v", n, readErr)
	}
	if taken != pieces || held != 0 {
		t.Errorf("seek: %d turns, %d not ended, want %d and 0", taken, held, pieces)
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestMediaReaderBrokenEntry: packs are untrusted. A broken entry is an error,
// never data beyond the declared size.
func TestMediaReaderBrokenEntry(t *testing.T) {
	t.Parallel()
	data := []byte(strings.Repeat("0123456789", 100))
	packed := deflate(t, data)

	short := header(zip.Deflate, data, packed)
	short.UncompressedSize64 *= 2
	long := header(zip.Store, data, data)
	long.UncompressedSize64 = 10
	for name, a := range map[string]*Archive{
		"unpacks to less than declared": mediaArchive(t, short, packed),
		"stores more than declared":     mediaArchive(t, long, data),
		"not deflate data":              mediaArchive(t, header(zip.Deflate, data, data), data),
	} {
		r := openMedia(t.Context(), t, a)
		if _, err := io.ReadAll(r); err == nil {
			t.Errorf("%s: read without an error", name)
		}
		if _, err := r.Seek(-1, io.SeekEnd); err != nil {
			t.Errorf("%s: seek: %v", name, err)
		}
		if _, err := r.Read(make([]byte, 1)); err == nil {
			t.Errorf("%s: read of the last byte without an error", name)
		}
	}
}

func TestMediaReaderNotOpened(t *testing.T) {
	t.Parallel()
	data := []byte("data")
	const lzma = 14
	a := mediaArchive(t, header(lzma, data, data), data)
	if _, err := a.MediaReader(t.Context(), mediaName, nil); !errors.Is(err, zip.ErrAlgorithm) {
		t.Errorf("unknown compression: err = %v, want zip.ErrAlgorithm", err)
	}
	var missing MediaNotFoundError
	if _, err := a.MediaReader(t.Context(), "Video/none.mp4", nil); !errors.As(err, &missing) {
		t.Errorf("missing file: err = %v, want MediaNotFoundError", err)
	}
}
