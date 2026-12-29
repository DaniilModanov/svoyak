package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"svoyak/game"
)

// This file keeps rooms on disk, one file per room, and brings them back when
// the server starts.
//
// Once in Options.SaveEvery the rooms that have changed are copied, each under
// its own lock for a moment, and then written with no lock of the game held. A
// crash loses what has happened since the last write. A disk that refuses is
// only logged: the game goes on, and the next round tries again.
//
// The files hold the tokens of the players and the passwords of rooms, so only
// their owner may read them, and what is in them never gets into the log.

const (
	saveVersion = 1 // grows when an older server would misread the file

	saveDirPerm  = 0o700
	saveFilePerm = 0o600
	saveExt      = ".json"
	saveTempExt  = ".tmp"

	// skippedTTL is how long a file that could not be restored is kept: the
	// owner may bring back the pack or the version of the server it needs.
	skippedTTL = 30 * 24 * time.Hour
)

var (
	errSaveVersion = errors.New("неизвестная версия формата")
	errSavePack    = errors.New("пакет изменился с тех пор")
	errSaveFormat  = errors.New("файл повреждён")
	errSaveUnread  = errors.New("файл не прочитан")
)

var roomID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// saveHeader is the part of the file that every version has.
type saveHeader struct {
	Version int    `json:"version"`
	Pack    string `json:"pack"`
}

type roomFile struct {
	saveHeader

	PackSum string      `json:"packSum"` // siq.Archive.Fingerprint
	Owner   clientAddr  `json:"owner"`   // counts towards Limits.RoomsPerAddr
	Room    *game.Saved `json:"room"`
}

// roomSaves is the folder with saved rooms.
type roomSaves struct {
	dir   string
	write func(path string, data []byte) error // writeAtomic, except in tests

	quit func() // ends the saving loop, once
	stop chan struct{}
	done chan struct{}

	mu      sync.Mutex     // one round of saving at a time; the game never waits for it
	written map[string]int // room ID → the revision on disk
	failing bool           // the last round had errors: they are logged once
}

// openSaves never fails: without a usable folder games are played unsaved.
func openSaves(dir string) *roomSaves {
	if err := os.MkdirAll(dir, saveDirPerm); err != nil {
		log.Printf("сохранения: %v", err)
	} else if err := os.Chmod(dir, saveDirPerm); err != nil { //nolint:gosec // G302: это папка, без x в неё не войти
		// It may have been there before, open to others.
		log.Printf("сохранения: %v", err)
	}
	stop := make(chan struct{})
	return &roomSaves{
		dir: dir, write: writeAtomic, written: map[string]int{},
		stop: stop, quit: sync.OnceFunc(func() { close(stop) }), done: make(chan struct{}),
	}
}

func (sv *roomSaves) path(id string) string { return filepath.Join(sv.dir, id+saveExt) }

// ---- saving ----

// saveLoop saves rooms until finishSaving.
func (s *Server) saveLoop() {
	defer close(s.saves.done)
	tick := time.NewTicker(s.opt.SaveEvery)
	defer tick.Stop()
	for {
		select {
		case <-s.saves.stop:
			return
		case <-tick.C:
			s.saveRooms()
		}
	}
}

// saveRooms writes the rooms that have changed and deletes the files of those
// that are gone.
func (s *Server) saveRooms() {
	sv := s.saves
	if sv == nil {
		return
	}
	sv.mu.Lock()
	defer sv.mu.Unlock()
	s.mu.RLock()
	rooms, owners := maps.Clone(s.rooms), maps.Clone(s.owners)
	s.mu.RUnlock()

	var failed error
	for id, room := range rooms {
		if err := sv.save(room, owners[id]); err != nil {
			failed = err
		}
	}
	for id := range sv.written {
		if rooms[id] != nil {
			continue
		}
		if err := os.Remove(sv.path(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = err
			continue
		}
		delete(sv.written, id)
	}
	switch {
	case failed != nil && !sv.failing:
		log.Printf("сохранения: игры идут, но на диск не записываются, пробуем дальше: %v", failed)
	case failed == nil && sv.failing:
		log.Print("сохранения: диск снова работает, игры записаны")
	}
	sv.failing = failed != nil
}

func (sv *roomSaves) save(room *game.Room, owner clientAddr) error {
	last, ok := sv.written[room.ID]
	if !ok {
		last = -1
	}
	state, revision := room.Save(last)
	if state == nil {
		return nil
	}
	pack := room.Pack()
	data, err := json.Marshal(roomFile{
		saveHeader: saveHeader{Version: saveVersion, Pack: pack.ID},
		PackSum:    pack.Archive.Fingerprint(), Owner: owner, Room: state,
	})
	if err != nil {
		return fmt.Errorf("комната %s: %w", room.ID, err)
	}
	if err := sv.write(sv.path(room.ID), data); err != nil {
		return err
	}
	sv.written[room.ID] = revision
	return nil
}

// writeAtomic replaces the file at once: whatever happens, there is either the
// old one or the new one, whole.
func writeAtomic(path string, data []byte) error {
	temp := path + saveTempExt
	//nolint:gosec // G304: путь собран сервером из папки сохранений и случайного ID комнаты
	f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, saveFilePerm)
	if err != nil {
		return fmt.Errorf("создать файл: %w", err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync() // or a power cut could leave the new name with no data
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = os.Rename(temp, path)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("записать файл: %w", err), os.Remove(temp))
	}
	return nil
}

// suspendRooms stops the clocks of all games before the players are cut off.
func (s *Server) suspendRooms() {
	if s.saves == nil {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, room := range s.rooms {
		room.Suspend()
	}
}

// finishSaving ends the loop and saves everything for the last time.
func (s *Server) finishSaving() {
	if s.saves == nil {
		return
	}
	s.saves.quit()
	<-s.saves.done
	s.saveRooms()
}

// ---- restoring ----

// foundSave is a file from the folder with saved rooms.
type foundSave struct {
	id      string // of the room
	file    *roomFile
	err     error // why it cannot be restored
	expired bool  // older than skippedTTL
}

// restoreRooms brings the saved rooms back, deletes the uploads nobody needs
// any more and starts saving. A file that cannot be restored is logged and
// skipped.
func (s *Server) restoreRooms() {
	if s.opt.SaveDir == "" {
		s.packs.CleanUploads(nil)
		return
	}
	s.saves = openSaves(s.opt.SaveDir)
	found, complete := s.saves.load(time.Now())
	if complete {
		keep := map[string]bool{}
		for _, f := range found {
			keep[f.file.Pack] = true
		}
		s.packs.CleanUploads(keep)
	} else {
		log.Print("сохранения: прочитаны не все, поэтому старые загрузки пока не удаляем")
	}
	for _, f := range found {
		if f.err == nil {
			f.err = s.restoreRoom(f.id, f.file)
		}
		if f.err == nil {
			continue
		}
		log.Printf("сохранения: комната %s пропущена: %v", f.id, f.err)
		if f.expired {
			s.saves.discard(f.id + saveExt)
		}
	}
	if n := len(s.rooms); n > 0 {
		log.Printf("сохранения: восстановлено комнат: %d", n)
	}
	go s.saveLoop()
}

func (s *Server) restoreRoom(id string, f *roomFile) error {
	if f.Room == nil || f.Room.ID != id {
		return errSaveFormat
	}
	pack, err := s.packs.Reopen(f.Pack)
	if err != nil {
		return err
	}
	if pack.Archive.Fingerprint() != f.PackSum {
		s.packs.Detach(pack)
		return errSavePack
	}
	room, err := game.Restore(f.Room, pack, s.opt.Game.OfflineTimeout)
	if err != nil {
		s.packs.Detach(pack)
		return fmt.Errorf("восстановить: %w", err)
	}
	s.rooms[id], s.owners[id] = room, f.Owner
	s.saves.written[id] = 0 // the file is there, and any change replaces it
	return nil
}

// load reads the folder. complete is false if there may be more saved rooms
// than found: the folder or a file could not be read.
func (sv *roomSaves) load(now time.Time) (found []foundSave, complete bool) {
	entries, err := os.ReadDir(sv.dir)
	if err != nil {
		log.Printf("сохранения: %v", err)
		return nil, false
	}
	complete = true
	for _, e := range entries {
		id, isTemp := strings.CutSuffix(e.Name(), saveExt+saveTempExt)
		if !isTemp {
			id = strings.TrimSuffix(e.Name(), saveExt)
		}
		if !roomID.MatchString(id) {
			continue // not ours
		}
		if isTemp {
			sv.discard(e.Name()) // the server was killed while writing it
			continue
		}
		file, err := readSave(sv.path(id))
		if errors.Is(err, errSaveUnread) {
			complete = false
			log.Printf("сохранения: комната %s пропущена: %v", id, err)
			continue
		}
		f := foundSave{id: id, file: file, err: err}
		if info, err := e.Info(); err == nil {
			f.expired = now.Sub(info.ModTime()) > skippedTTL
		}
		found = append(found, f)
	}
	return found, complete
}

// readSave returns what it could make out of the file, at least the header,
// together with the error: the pack it names must be kept too. The errors of
// the JSON decoder may quote the file, so they are not passed on.
func readSave(path string) (*roomFile, error) {
	var f roomFile
	data, err := os.ReadFile(path) //nolint:gosec // G304: имя файла проверено, папку задаёт владелец сервера
	if err != nil {
		return &f, fmt.Errorf("%w: %w", errSaveUnread, err)
	}
	if json.Unmarshal(data, &f.saveHeader) != nil {
		return &f, errSaveFormat
	}
	if f.Version != saveVersion {
		return &f, fmt.Errorf("%w: %d", errSaveVersion, f.Version)
	}
	full := f
	if json.Unmarshal(data, &full) != nil {
		return &f, errSaveFormat
	}
	return &full, nil
}

func (sv *roomSaves) discard(name string) {
	if err := os.Remove(filepath.Join(sv.dir, name)); err != nil {
		log.Printf("сохранения: %v", err)
	}
}
