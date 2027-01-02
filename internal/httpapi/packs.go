package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"svoyak/internal/randhex"
	"svoyak/internal/siq"
	"svoyak/internal/usecase/game"
)

// PackInfo — описание пакета для списка на главной.
type PackInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	File      string `json:"file"`
	Rounds    int    `json:"rounds"`
	Questions int    `json:"questions"`
	Uploaded  bool   `json:"uploaded"`
	Error     string `json:"error,omitempty"`
}

type packEntry struct {
	info PackInfo
	pack *game.Pack
}

// upload is a pack a user sent for a room they are creating. It is not in
// the shared list: whoever uploaded it gets the (unguessable) ID and spends it
// on one room, which then owns the file.
type upload struct {
	entry   *packEntry
	path    string
	created time.Time
}

// ErrTooManyUploads is returned when the server already keeps MaxLive
// uploaded packs.
var ErrTooManyUploads = errors.New("Сервер перегружен загрузками")

// Тексты ошибок показываются пользователю как есть.
var (
	errPackNotFound = errors.New("Пакет не найден")
	errPackBroken   = errors.New("Пакет не открывается")
	errPackTaken    = errors.New("Пакет уже занят другой комнатой")
	errPackInvalid  = errors.New("Не удалось прочитать пакет")
)

const (
	packExt       = ".siq"
	uploadPrefix  = "u-" // ID и имя файла загруженного пакета
	uploadDirPerm = 0o750
	uploadIDBytes = 16 // 128 бит: по ID загрузку можно взять в комнату
	hashIDBytes   = 5
)

// uploadID is what Add names uploads; the file is the same plus packExt.
var uploadID = regexp.MustCompile(`^` + uploadPrefix + `[0-9a-f]{32}$`)

// PackStore хранит пакеты из папки (game_examples) и загруженные пользователями.
type PackStore struct {
	dir       string
	uploadDir string
	// maxLive caps uploaded packs on disk: waiting for a room or owned by one.
	maxLive int

	mu      sync.Mutex
	byID    map[string]*packEntry // library packs from dir
	pending map[string]*upload    // uploads not yet taken by a room
	owned   map[*game.Pack]string // uploads taken by a room → file path
	writing int                   // uploads still being received

	disk *diskQuota
}

// NewPackStore opens the store. Uploads left over from a previous run stay
// until CleanUploads.
func NewPackStore(dir, uploadDir string, maxLive int, maxStored int64) (*PackStore, error) {
	if err := os.MkdirAll(uploadDir, uploadDirPerm); err != nil {
		return nil, fmt.Errorf("папка загрузок: %w", err)
	}
	return &PackStore{
		dir: dir, uploadDir: uploadDir, maxLive: maxLive,
		byID: map[string]*packEntry{}, pending: map[string]*upload{}, owned: map[*game.Pack]string{},
		disk: &diskQuota{max: maxStored, sizes: map[string]int64{}},
	}, nil
}

// CleanUploads deletes the uploads left over from a previous run that are at
// least minAge old, except the packs with these IDs: saved rooms play them.
// Files with other names are not the server's. The rest count towards the space
// uploads may take. Call it before Add.
func (ps *PackStore) CleanUploads(keep map[string]bool, minAge time.Duration) {
	old, err := filepath.Glob(filepath.Join(ps.uploadDir, uploadPrefix+"*"+packExt))
	if err != nil {
		log.Printf("пакеты: старые загрузки не найти: %v", err)
	}
	for _, f := range old {
		id := strings.TrimSuffix(filepath.Base(f), packExt)
		if !uploadID.MatchString(id) {
			continue
		}
		info, err := os.Stat(f)
		if err == nil {
			ps.disk.add(f, info.Size())
		}
		if keep[id] || (minAge > 0 && (err != nil || time.Since(info.ModTime()) < minAge)) {
			continue
		}
		ps.removeFile(f)
	}
}

// Reopen returns the pack of a saved room. An upload belongs to that room
// again, as after Take.
func (ps *PackStore) Reopen(id string) (*game.Pack, error) {
	if !strings.HasPrefix(id, uploadPrefix) {
		return ps.Take(id)
	}
	if !uploadID.MatchString(id) { // the ID comes from a file and names another one
		return nil, errPackNotFound
	}
	path := ps.uploadPath(id)
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, taken := range ps.owned {
		if taken == path {
			return nil, errPackTaken
		}
	}
	e := openEntry(id, path, filepath.Base(path), true)
	if e.pack == nil {
		return nil, fmt.Errorf("%w: %s", errPackBroken, e.info.Error)
	}
	ps.owned[e.pack] = path
	return e.pack, nil
}

// Detach closes the uploaded pack of a room but leaves the file for Reopen
// after a restart. Library packs are left alone.
func (ps *PackStore) Detach(p *game.Pack) {
	ps.mu.Lock()
	path, ok := ps.owned[p]
	delete(ps.owned, p)
	ps.mu.Unlock()
	if ok {
		closePack(p, path)
	}
}

// List сканирует папку пакетов и возвращает пакеты библиотеки. Загруженные
// пользователями пакеты в список не попадают.
func (ps *PackStore) List() []PackInfo {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if entries, err := os.ReadDir(ps.dir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), packExt) {
				continue
			}
			id := "f-" + shortHash(e.Name())
			if _, ok := ps.byID[id]; ok {
				continue
			}
			ps.byID[id] = openEntry(id, filepath.Join(ps.dir, e.Name()), e.Name(), false)
		}
	}
	out := make([]PackInfo, 0, len(ps.byID))
	for _, e := range ps.byID {
		out = append(out, e.info)
	}
	slices.SortFunc(out, func(a, b PackInfo) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Take returns the pack for a new room. A library pack is shared by rooms;
// an upload is handed over once, and the room must Release it when closed.
func (ps *PackStore) Take(id string) (*game.Pack, error) {
	ps.mu.Lock()
	if u, ok := ps.pending[id]; ok {
		delete(ps.pending, id)
		ps.owned[u.entry.pack] = u.path
		ps.mu.Unlock()
		return u.entry.pack, nil
	}
	e, ok := ps.byID[id]
	ps.mu.Unlock()
	if !ok {
		ps.List()
		ps.mu.Lock()
		e, ok = ps.byID[id]
		ps.mu.Unlock()
	}
	if !ok {
		return nil, errPackNotFound
	}
	if e.pack == nil {
		return nil, fmt.Errorf("%w: %s", errPackBroken, e.info.Error)
	}
	return e.pack, nil
}

// Release frees an uploaded pack once its room is gone: closes the archive
// and deletes the file. Library packs are left alone.
func (ps *PackStore) Release(p *game.Pack) {
	ps.mu.Lock()
	path, ok := ps.owned[p]
	delete(ps.owned, p)
	ps.mu.Unlock()
	if ok {
		ps.discard(p, path)
	}
}

// Expire frees uploads that no room took within ttl.
func (ps *PackStore) Expire(now time.Time, ttl time.Duration) {
	var old []*upload
	ps.mu.Lock()
	for id, u := range ps.pending {
		if now.Sub(u.created) > ttl {
			old = append(old, u)
			delete(ps.pending, id)
		}
	}
	ps.mu.Unlock()
	for _, u := range old {
		ps.discard(u.entry.pack, u.path)
	}
}

// Close closes every pack and deletes all uploads but the detached. Nobody may use the store or
// its packs afterwards.
func (ps *PackStore) Close() {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, u := range ps.pending {
		ps.discard(u.entry.pack, u.path)
	}
	for p, path := range ps.owned {
		ps.discard(p, path)
	}
	for _, e := range ps.byID {
		if e.pack == nil {
			continue
		}
		if err := e.pack.Archive.Close(); err != nil {
			log.Printf("пакеты: закрытие %s: %v", e.info.File, err)
		}
	}
	clear(ps.pending)
	clear(ps.owned)
	clear(ps.byID)
}

func closePack(p *game.Pack, path string) {
	if err := p.Archive.Close(); err != nil {
		log.Printf("пакеты: закрытие %s: %v", path, err)
	}
}

// Add сохраняет загруженный .siq во временную папку и открывает его.
func (ps *PackStore) Add(r io.Reader, filename string) (PackInfo, error) {
	ps.mu.Lock()
	if ps.writing+len(ps.pending)+len(ps.owned) >= ps.maxLive {
		ps.mu.Unlock()
		return PackInfo{}, ErrTooManyUploads
	}
	ps.writing++ // hold the slot while the file is received
	ps.mu.Unlock()
	defer func() {
		ps.mu.Lock()
		ps.writing--
		ps.mu.Unlock()
	}()
	id := uploadPrefix + randhex.String(uploadIDBytes)
	path := ps.uploadPath(id)
	if err := ps.saveFile(path, r); err != nil {
		return PackInfo{}, err
	}
	e := openEntry(id, path, filepath.Base(filename), true)
	if e.pack == nil {
		ps.removeFile(path)
		return PackInfo{}, fmt.Errorf("%w: %s", errPackInvalid, e.info.Error)
	}
	ps.mu.Lock()
	ps.pending[id] = &upload{entry: e, path: path, created: time.Now()}
	ps.mu.Unlock()
	return e.info, nil
}

func (ps *PackStore) discard(p *game.Pack, path string) {
	closePack(p, path)
	ps.removeFile(path)
}

func (ps *PackStore) uploadPath(id string) string {
	return filepath.Join(ps.uploadDir, id+packExt)
}

// saveFile writes r to a new file and leaves nothing behind on failure.
func (ps *PackStore) saveFile(path string, r io.Reader) error {
	f, err := os.Create(path) //nolint:gosec // G304: путь собран сервером из папки загрузок и случайного ID
	if err != nil {
		return fmt.Errorf("создать файл: %w", err)
	}
	_, err = io.Copy(&quotaWriter{file: f, path: path, disk: ps.disk}, r)
	if err == nil {
		err = f.Sync() // a saved room will need it even after a power cut
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = syncDir(filepath.Dir(path))
	}
	if err != nil {
		ps.removeFile(path)
		return fmt.Errorf("сохранить файл: %w", err)
	}
	return nil
}

func (ps *PackStore) removeFile(path string) {
	if err := os.Remove(path); err != nil {
		log.Printf("пакеты: удаление %s: %v", path, err)
		return
	}
	ps.disk.forget(path)
}

// errNoSpace is returned when uploads take all the space they may.
var errNoSpace = errors.New("место для загрузок кончилось")

// diskQuota limits the space all uploads take together, including those being
// received and those no room has claimed after a restart.
type diskQuota struct {
	max int64

	mu    sync.Mutex
	used  int64
	sizes map[string]int64 // path → bytes
}

// add counts n more bytes of the file, whether they fit or not.
func (q *diskQuota) add(path string, n int64) (fits bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.used += n
	q.sizes[path] += n
	return q.used <= q.max
}

func (q *diskQuota) forget(path string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.used -= q.sizes[path]
	delete(q.sizes, path)
}

// quotaWriter writes the file while it fits.
type quotaWriter struct {
	file *os.File
	path string
	disk *diskQuota
}

func (w *quotaWriter) Write(p []byte) (int, error) {
	if !w.disk.add(w.path, int64(len(p))) {
		return 0, errNoSpace
	}
	return w.file.Write(p) //nolint:wrapcheck // обёртка прозрачна: ошибку диска отдаём как есть
}

func openEntry(id, path, file string, uploaded bool) *packEntry {
	name := strings.TrimSuffix(file, filepath.Ext(file))
	e := &packEntry{info: PackInfo{ID: id, File: file, Name: name, Uploaded: uploaded}}
	a, err := siq.Open(path)
	if err != nil {
		e.info.Error = err.Error()
		return e
	}
	p := a.Package
	if err := p.Validate(); err != nil {
		e.info.Error = errors.Join(err, a.Close()).Error()
		return e
	}
	if strings.TrimSpace(p.Name) != "" {
		e.info.Name = p.Name
	}
	e.info.Rounds = len(p.Rounds)
	for _, rd := range p.Rounds {
		for _, t := range rd.Themes {
			e.info.Questions += len(t.Questions)
		}
	}
	e.pack = &game.Pack{ID: id, Archive: a}
	return e
}

// shortHash derives a stable pack ID from a file name. A few bytes are enough:
// the ID only has to be stable and unlikely to collide by accident, it is not
// a security boundary (anyone can see pack IDs in the list).
func shortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:hashIDBytes])
}
