package siq

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
)

// Turn waits until some more unpacking may be done; done ends the turn. It
// returns an error once ctx is done. The caller of MediaReader uses it to
// bound how much CPU all readers take together.
type Turn func(ctx context.Context) (done func(), err error)

// noQueue is the Turn that never waits.
func noQueue(ctx context.Context) (done func(), err error) {
	return func() {}, ctx.Err() //nolint:wrapcheck // свою причину добавит Read
}

// skipChunk is how much a seek unpacks in one turn. It takes milliseconds, so
// long seeks do not keep short ones waiting.
const skipChunk = 1 << 20

var (
	errSeekWhence   = errors.New("siq: seek: invalid whence")
	errSeekNegative = errors.New("siq: seek: negative position")
)

// MediaReader opens a media file by its logical path for reading from any
// position. The file is never held in memory: an entry stored without
// compression is read from the archive at its offset, a compressed one is
// unpacked on the fly. Deflate has no random access, so there a seek costs
// unpacking everything before the new position (backwards, from the start of
// the file); that work is done in turns (nil: at once) and stops when ctx is
// done.
//
// The CRC of a stored entry is not checked: that would take reading all of it.
func (a *Archive) MediaReader(ctx context.Context, path string, turn Turn) (io.ReadSeekCloser, error) {
	f, ok := a.media[path]
	if !ok {
		return nil, MediaNotFoundError(path)
	}
	// Sizes that differ mean a broken entry; the unpacking reader reports it.
	if f.Method == zip.Store && f.CompressedSize64 == f.UncompressedSize64 {
		raw, err := f.OpenRaw()
		if err != nil {
			return nil, fmt.Errorf("siq: open media %q: %w", path, err)
		}
		if rs, ok := raw.(io.ReadSeeker); ok {
			return storedReader{rs}, nil
		}
	}
	// Open now, so that a broken header or an unknown compression method is
	// an error here and not in the middle of the file.
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("siq: open media %q: %w", path, err)
	}
	if turn == nil {
		turn = noQueue
	}
	return &unpackReader{
		file: f, size: f.FileInfo().Size(), rc: rc,
		turn: func() (func(), error) { return turn(ctx) },
	}, nil
}

// storedReader reads an uncompressed entry right from the archive file, which
// stays open: it belongs to the Archive.
type storedReader struct{ io.ReadSeeker }

func (storedReader) Close() error { return nil }

// unpackReader makes a compressed entry seekable. Seek only remembers the
// position; Read unpacks up to it.
type unpackReader struct {
	file *zip.File
	size int64
	turn func() (done func(), err error)

	rc  io.ReadCloser // nil after a failed reopen
	at  int64         // position of rc
	pos int64         // position asked for by Seek
}

func (u *unpackReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += u.pos
	case io.SeekEnd:
		offset += u.size
	default:
		return 0, errSeekWhence
	}
	if offset < 0 {
		return 0, errSeekNegative
	}
	u.pos = offset
	return offset, nil
}

func (u *unpackReader) Read(p []byte) (int, error) {
	if u.pos >= u.size {
		return 0, io.EOF
	}
	if err := u.advance(); err != nil {
		return 0, fmt.Errorf("siq: media %q: %w", u.file.Name, err)
	}
	n, err := u.rc.Read(p)
	u.at += int64(n)
	u.pos = u.at
	if err != nil && !errors.Is(err, io.EOF) {
		return n, fmt.Errorf("siq: media %q: %w", u.file.Name, err)
	}
	return n, err //nolint:wrapcheck // здесь только nil или io.EOF, а io.EOF по контракту io.Reader не оборачивают
}

func (u *unpackReader) Close() error {
	if u.rc == nil {
		return nil
	}
	rc := u.rc
	u.rc = nil
	if err := rc.Close(); err != nil {
		return fmt.Errorf("siq: close media: %w", err)
	}
	return nil
}

// advance moves rc to pos.
func (u *unpackReader) advance() error {
	if u.rc == nil || u.pos < u.at {
		if err := u.reopen(); err != nil {
			return err
		}
	}
	for u.at < u.pos {
		done, err := u.turn()
		if err != nil {
			return err
		}
		n, err := io.CopyN(io.Discard, u.rc, min(skipChunk, u.pos-u.at))
		done()
		u.at += n
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		if err != nil {
			return fmt.Errorf("skip: %w", err)
		}
	}
	return nil
}

// reopen starts unpacking from the beginning of the entry.
func (u *unpackReader) reopen() error {
	if err := u.Close(); err != nil {
		return err
	}
	rc, err := u.file.Open()
	if err != nil {
		return fmt.Errorf("reopen: %w", err)
	}
	u.rc, u.at = rc, 0
	return nil
}
