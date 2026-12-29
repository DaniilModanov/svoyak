package server

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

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

// PackStore хранит пакеты из папки (game_examples) и загруженные пользователями.
type PackStore struct {
	dir       string
	uploadDir string

	mu   sync.Mutex
	byID map[string]*packEntry
}

func NewPackStore(dir, uploadDir string) (*PackStore, error) {
	if err := os.MkdirAll(uploadDir, 0o755); err != nil {
		return nil, err
	}
	return &PackStore{dir: dir, uploadDir: uploadDir, byID: map[string]*packEntry{}}, nil
}

// List сканирует папку пакетов и возвращает все известные пакеты.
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
	sort.Slice(out, func(i, j int) bool {
		if out[i].Uploaded != out[j].Uploaded {
			return out[i].Uploaded
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (ps *PackStore) Get(id string) (*game.Pack, error) {
	ps.mu.Lock()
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

// Add сохраняет загруженный .siq во временную папку и открывает его.
func (ps *PackStore) Add(r io.Reader, filename string) (PackInfo, error) {
	id := "u-" + randhex.String(5)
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
	ps.byID[id] = e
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
