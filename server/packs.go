package server

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"svoyak/game"
	"svoyak/internal/randhex"
	"svoyak/siq"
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
var ErrTooManyUploads = errors.New("Сервер перегружен загрузками, попробуйте позже")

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
}

// NewPackStore opens the store. Uploads left over from a previous run are
// deleted: no room can own them any more.
func NewPackStore(dir, uploadDir string, maxLive int) (*PackStore, error) {
	if err := os.MkdirAll(uploadDir, 0o755); err != nil {
		return nil, err
	}
	if old, err := filepath.Glob(filepath.Join(uploadDir, "u-*.siq")); err == nil {
		for _, f := range old {
			if err := os.Remove(f); err != nil {
				log.Printf("пакеты: не удалось удалить %s: %v", f, err)
			}
		}
	}
	return &PackStore{
		dir: dir, uploadDir: uploadDir, maxLive: maxLive,
		byID: map[string]*packEntry{}, pending: map[string]*upload{}, owned: map[*game.Pack]string{},
	}, nil
}

// List сканирует папку пакетов и возвращает пакеты библиотеки. Загруженные
// пользователями пакеты в список не попадают.
func (ps *PackStore) List() []PackInfo {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if entries, err := os.ReadDir(ps.dir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".siq") {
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
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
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
		return nil, errors.New("Пакет не найден")
	}
	if e.pack == nil {
		return nil, fmt.Errorf("Пакет не открывается: %s", e.info.Error)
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
		discard(p, path)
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
		discard(u.entry.pack, u.path)
	}
}

func discard(p *game.Pack, path string) {
	if err := p.Archive.Close(); err != nil {
		log.Printf("пакеты: закрытие %s: %v", path, err)
	}
	if err := os.Remove(path); err != nil {
		log.Printf("пакеты: удаление %s: %v", path, err)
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
	id := "u-" + randhex.String(16)
	path := filepath.Join(ps.uploadDir, id+".siq")
	f, err := os.Create(path)
	if err != nil {
		return PackInfo{}, err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		os.Remove(path)
		return PackInfo{}, err
	}
	f.Close()
	e := openEntry(id, path, filepath.Base(filename), true)
	if e.pack == nil {
		os.Remove(path)
		return PackInfo{}, fmt.Errorf("Не удалось прочитать пакет: %s", e.info.Error)
	}
	ps.mu.Lock()
	ps.pending[id] = &upload{entry: e, path: path, created: time.Now()}
	ps.mu.Unlock()
	return e.info, nil
}

func openEntry(id, path, file string, uploaded bool) *packEntry {
	e := &packEntry{info: PackInfo{ID: id, File: file, Name: strings.TrimSuffix(file, filepath.Ext(file)), Uploaded: uploaded}}
	a, err := siq.Open(path)
	if err != nil {
		e.info.Error = err.Error()
		return e
	}
	p := a.Package
	if err := p.Validate(); err != nil {
		a.Close()
		e.info.Error = err.Error()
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

// shortHash derives a stable pack ID from a file name. SHA-1 is fine here:
// the ID only has to be stable and unlikely to collide by accident, it is not
// a security boundary (anyone can see pack IDs in the list).
func shortHash(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:5])
}
