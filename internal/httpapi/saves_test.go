package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/usecase/game"
)

var errDisk = errors.New("на устройстве не осталось свободного места")

// savingOptions are for a server that saves games. serve notes the other
// folders in them, so that the next server gets the same.
func savingOptions(t *testing.T) *Options {
	t.Helper()
	return &Options{SaveDir: filepath.Join(t.TempDir(), "saves"), SaveEvery: 5 * time.Millisecond}
}

// shut stops the server as a signal does.
func (sv *serving) shut(t *testing.T) {
	t.Helper()
	sv.stop()
	if err := sv.wait(t, 5*time.Second); err != nil {
		t.Fatal(err)
	}
}

// serveSaving is serve for a server that must not outlive the test: it writes
// to folders that are about to be deleted.
func serveSaving(t *testing.T, opt *Options) *serving {
	t.Helper()
	sv := serve(t, opt)
	t.Cleanup(func() {
		sv.stop()
		for err := range sv.result { // closed when the server is done
			t.Logf("остановлен после теста: %v", err)
		}
	})
	return sv
}

func saveFiles(t *testing.T, opt *Options) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(opt.SaveDir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func (sv *serving) act(t *testing.T, member joinResp, a entity.Action) {
	t.Helper()
	path := sv.url + "/api/rooms/" + member.RoomID + "/action"
	if code := callAs(t, caller{token: member.Token}, http.MethodPost, path, a, nil); code != http.StatusOK {
		t.Fatalf("%s: %d", a.Type, code)
	}
}

func (sv *serving) view(t *testing.T, member joinResp) game.View {
	t.Helper()
	link, cookie := streamAccess(t, sv.url, member)
	code, view := getStream(t, link, nil, cookie)
	if code != http.StatusOK {
		t.Fatalf("events: %d", code)
	}
	return view
}

// uploadedGame starts a game on an uploaded pack, up to its first question.
func (sv *serving) uploadedGame(t *testing.T) (host, anna joinResp) {
	t.Helper()
	_, info := uploadPack(t, sv.url, testPackBytes(t))
	req := createReq{UserName: showmanName, PackID: info.ID, Role: entity.RoleShowman, Password: lockWord}
	if code := call(t, http.MethodPost, sv.url+"/api/rooms", req, &host); code != http.StatusOK {
		t.Fatalf("create: %d", code)
	}
	join := joinReq{UserName: annaName, Role: entity.RolePlayer, Password: lockWord}
	if code := call(t, http.MethodPost, sv.url+"/api/rooms/"+host.RoomID+"/join", join, &anna); code != http.StatusOK {
		t.Fatalf("join: %d", code)
	}
	sv.act(t, host, entity.Action{Type: entity.ActionStart})
	sv.act(t, host, entity.Action{Type: entity.ActionNext})
	sv.act(t, host, entity.Action{Type: entity.ActionPick})
	sv.act(t, host, entity.Action{Type: entity.ActionSetScore, Amount: 700})
	return host, anna
}

// ---- restart ----

func TestPlannedRestart(t *testing.T) {
	t.Parallel()
	opt := savingOptions(t)
	first := serveSaving(t, opt)
	host, anna := first.uploadedGame(t)
	createRoom(t, first.url)                                                          // on a library pack
	if code, _ := uploadPack(t, first.url, testPackBytes(t)); code != http.StatusOK { // no room takes it
		t.Fatalf("upload: %d", code)
	}
	_, cookie := streamAccess(t, first.url, anna)
	first.shut(t)
	if n := len(uploadFiles(t, first.Server)); n != 1 {
		t.Errorf("%d uploads left, want 1: the room's", n)
	}

	second := serveSaving(t, opt)
	link, _ := streamAccess(t, second.url, anna)
	code, view := getStream(t, link, nil, cookie) // the browser still has the old one
	if code != http.StatusOK || !view.Paused || view.Phase != entity.PhaseQuestion ||
		view.Me.Role != entity.RolePlayer || view.Me.Name != annaName || view.Seats[0].Score != 700 {
		t.Fatalf("after restart: %d, %+v", code, view)
	}
	if view.TimeLeft <= 0 {
		t.Errorf("time left = %d ms", view.TimeLeft)
	}
	media := second.url + view.Question.Content[1].URL
	if code, _ := fetch(t, media); code != http.StatusOK {
		t.Errorf("media: %d", code)
	}
	join := second.url + "/api/rooms/" + host.RoomID + "/join"
	if code := call(t, http.MethodPost, join, joinReq{UserName: "x"}, nil); code != http.StatusForbidden {
		t.Errorf("join without the password: %d", code)
	}
	second.act(t, host, entity.Action{Type: entity.ActionResume})
	if view := second.view(t, host); view.Paused || view.Phase != entity.PhaseQuestion {
		t.Errorf("after resume: %+v", view)
	}
}

// TestRestoredRoomsHaveOwners: a restart does not free anybody from the limit
// on rooms.
func TestRestoredRoomsHaveOwners(t *testing.T) {
	t.Parallel()
	opt := savingOptions(t)
	opt.ClientIPHeader, opt.Limits.RoomsPerAddr = testIPHeader, 1
	create := func(sv *serving) int {
		req := createReq{UserName: showmanName, PackID: libraryPackID(t, sv.url)}
		return callAs(t, caller{ip: homeA}, http.MethodPost, sv.url+"/api/rooms", req, nil)
	}
	first := serveSaving(t, opt)
	if code := create(first); code != http.StatusOK {
		t.Fatalf("create: %d", code)
	}
	first.shut(t)
	if code := create(serveSaving(t, opt)); code != http.StatusTooManyRequests {
		t.Errorf("one more room after restart: %d, want 429", code)
	}
}

// TestSavesArePrivate: the files hold tokens, so nobody else may read them.
func TestSavesArePrivate(t *testing.T) {
	t.Parallel()
	opt := savingOptions(t)
	//nolint:gosec // G301: проверяем, что сервер закроет слишком открытую папку
	if err := os.Mkdir(opt.SaveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sv := serveSaving(t, opt)
	host := createRoom(t, sv.url)
	waitFor(t, func() bool { return len(saveFiles(t, opt)) == 1 })
	sv.shut(t)
	files := saveFiles(t, opt)
	for path, want := range map[string]os.FileMode{opt.SaveDir: saveDirPerm, files[0]: saveFilePerm} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s: %o, want %o", path, got, want)
		}
	}
	if name := filepath.Base(files[0]); name != host.RoomID+saveExt {
		t.Errorf("file name %q", name)
	}
}

// TestOpenedSavesAreClosed: a file that others may read is closed to them at
// startup, even if it is of no use.
func TestOpenedSavesAreClosed(t *testing.T) {
	t.Parallel()
	opt := savingOptions(t)
	if err := os.Mkdir(opt.SaveDir, saveDirPerm); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(opt.SaveDir, strings.Repeat("a", 32)+saveExt)
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil { //nolint:gosec // G306: такой файл и нужен проверке
		t.Fatal(err)
	}
	serveSaving(t, opt)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != saveFilePerm {
		t.Errorf("%o, want %o", got, saveFilePerm)
	}
}

func TestClosedRoomFreesSave(t *testing.T) {
	t.Parallel()
	opt := savingOptions(t)
	opt.RoomIdleTTL = time.Nanosecond
	sv := serveSaving(t, opt)
	sv.uploadedGame(t)
	waitFor(t, func() bool { return len(saveFiles(t, opt)) == 1 })
	sv.sweep(time.Now())
	if files := saveFiles(t, opt); len(files) != 0 {
		t.Errorf("saves left: %v", files)
	}
	if files := uploadFiles(t, sv.Server); len(files) != 0 {
		t.Errorf("uploads left: %v", files)
	}
}

// ---- damaged files ----

// damage changes the save of a room and returns the pack it needs.
func damage(t *testing.T, path string, change func(f *roomFile) []byte) (pack string) {
	t.Helper()
	f, err := readSave(path)
	if err != nil {
		t.Fatal(err)
	}
	pack = f.Pack
	data := change(f)
	if data == nil {
		if data, err = json.Marshal(f); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, data, saveFilePerm); err != nil {
		t.Fatal(err)
	}
	return pack
}

// TestBadSavesAreSkipped: whatever is in one file, the server starts and the
// other rooms are back.
func TestBadSavesAreSkipped(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change   func(f *roomFile) []byte
		keepPack bool // the file still needs it, or does not say which one it needs
	}{
		"empty":     {func(*roomFile) []byte { return []byte{} }, true},
		"garbage":   {func(*roomFile) []byte { return []byte("\x00\x01 not JSON") }, true},
		"cut short": {func(*roomFile) []byte { return []byte(`{"version":1,"pack":"u-`) }, true},
		"wrong type": {func(f *roomFile) []byte {
			return fmt.Appendf(nil, `{"version":1,"pack":%q,"room":7}`, f.Pack)
		}, true},
		"no room":         {func(f *roomFile) []byte { f.Room = nil; return nil }, true},
		"another room":    {func(f *roomFile) []byte { f.Room.ID = "x"; return nil }, true},
		"no players":      {func(f *roomFile) []byte { f.Room.Clients = nil; return nil }, true},
		"later version":   {func(f *roomFile) []byte { f.Version = saveVersion + 1; return nil }, true},
		"earlier version": {func(f *roomFile) []byte { f.Version = 0; return nil }, true},
		"another pack":    {func(f *roomFile) []byte { f.PackSum = "x"; return nil }, true},
		"no such pack":    {func(f *roomFile) []byte { f.Pack = "u-0"; return nil }, false},
		"no library pack": {func(f *roomFile) []byte { f.Pack = "f-0"; return nil }, false},
		"path for a pack": {func(f *roomFile) []byte { f.Pack = "u-/../../x"; return nil }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			opt := savingOptions(t)
			first := serveSaving(t, opt)
			good, _ := first.uploadedGame(t)
			bad, _ := first.uploadedGame(t)
			first.shut(t)
			path := filepath.Join(opt.SaveDir, bad.RoomID+saveExt)
			pack := damage(t, path, c.change)

			second := serveSaving(t, opt)
			if code := call(t, http.MethodGet, second.url+"/api/rooms/"+good.RoomID, nil, nil); code != http.StatusOK {
				t.Errorf("the good room: %d", code)
			}
			if code := call(t, http.MethodGet, second.url+"/api/rooms/"+bad.RoomID, nil, nil); code != http.StatusNotFound {
				t.Errorf("the bad room: %d", code)
			}
			if _, err := os.Stat(path); err != nil {
				t.Errorf("a recent file is not kept: %v", err)
			}
			_, err := os.Stat(filepath.Join(opt.UploadDir, pack+packExt))
			if kept := err == nil; kept != c.keepPack {
				t.Errorf("pack kept: %v, want %v", kept, c.keepPack)
			}
		})
	}
}

// TestTwoSavesOfOnePack: an upload belongs to one room only.
func TestTwoSavesOfOnePack(t *testing.T) {
	t.Parallel()
	opt := savingOptions(t)
	first := serveSaving(t, opt)
	first.uploadedGame(t)
	other, _ := first.uploadedGame(t)
	first.shut(t)
	files := saveFiles(t, opt)
	packs := make([]string, 0, len(files))
	for _, path := range files {
		packs = append(packs, damage(t, path, func(*roomFile) []byte { return nil }))
	}
	path := filepath.Join(opt.SaveDir, other.RoomID+saveExt)
	damage(t, path, func(f *roomFile) []byte {
		for _, p := range packs {
			if p != f.Pack {
				f.Pack = p
				return nil
			}
		}
		return nil
	})
	second := serveSaving(t, opt)
	var rooms []game.RoomInfo
	call(t, http.MethodGet, second.url+"/api/rooms", nil, &rooms)
	if len(rooms) != 1 {
		t.Errorf("%d rooms, want 1", len(rooms))
	}
}

func TestOldLeftoversAreRemoved(t *testing.T) {
	t.Parallel()
	opt := savingOptions(t)
	if err := os.Mkdir(opt.SaveDir, saveDirPerm); err != nil {
		t.Fatal(err)
	}
	put := func(name string, age time.Duration) string {
		path := filepath.Join(opt.SaveDir, name)
		if err := os.WriteFile(path, []byte("{"), saveFilePerm); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	id := strings.Repeat("a", 31)
	kept := map[string]bool{
		put(id+"0"+saveExt, skippedTTL+time.Hour):   false,
		put(id+"1"+saveExt, skippedTTL-time.Hour):   true,
		put(id+"2"+saveExt+saveTempExt, 0):          false,
		put("notes.json", 2*skippedTTL):             true,
		put("notes"+saveExt+saveTempExt, time.Hour): true,
	}
	serveSaving(t, opt)
	for path, want := range kept {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s: kept = %v, want %v", filepath.Base(path), err == nil, want)
		}
	}
}

// age makes the file look like it was written long ago.
func age(t *testing.T, path string) {
	t.Helper()
	at := time.Now().Add(-skippedTTL - time.Hour)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// TestUnreadSave: if a save cannot be read, nobody knows which pack it needs,
// so none is deleted, but not for ever.
func TestUnreadSave(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		oldSave, oldUpload       bool
		saveStays, uploadsRemain bool
	}{
		"recent":            {false, false, true, true},
		"old, never needed": {false, true, true, false},
		"expired":           {true, false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			opt := savingOptions(t)
			first := serveSaving(t, opt)
			host, _ := first.uploadedGame(t)
			first.shut(t)
			path := filepath.Join(opt.SaveDir, host.RoomID+saveExt)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, saveDirPerm); err != nil { // reading it is an error for root too
				t.Fatal(err)
			}
			if c.oldSave {
				age(t, path)
			}
			if c.oldUpload {
				age(t, uploadFiles(t, first.Server)[0])
			}
			second := serveSaving(t, opt)
			if got := len(saveFiles(t, opt)) == 1; got != c.saveStays {
				t.Errorf("save stays: %v, want %v", got, c.saveStays)
			}
			if got := len(uploadFiles(t, second.Server)) == 1; got != c.uploadsRemain {
				t.Errorf("upload stays: %v, want %v", got, c.uploadsRemain)
			}
		})
	}
}

// ---- bad disk ----

func (sv *serving) setWrite(write func(path string, data []byte) error) {
	sv.saves.mu.Lock()
	defer sv.saves.mu.Unlock()
	sv.saves.write = write
}

func (sv *serving) setRemove(remove func(path string) error) {
	sv.saves.mu.Lock()
	defer sv.saves.mu.Unlock()
	sv.saves.remove = remove
}

// TestSlowDiskDoesNotHoldGame: while the disk is stuck, people join and play.
func TestSlowDiskDoesNotHoldGame(t *testing.T) {
	t.Parallel()
	sv := serveSaving(t, savingOptions(t))
	stuck, release := make(chan struct{}, 1), make(chan struct{})
	sv.setWrite(func(path string, data []byte) error {
		select {
		case stuck <- struct{}{}:
		default:
		}
		<-release
		return writeAtomic(path, data)
	})
	host := createRoom(t, sv.url)
	<-stuck
	joinRoom(t, sv.url, host.RoomID, annaName)
	sv.act(t, host, entity.Action{Type: entity.ActionStart})
	createRoom(t, sv.url)
	if view := sv.view(t, host); view.Phase != entity.PhaseRoundIntro {
		t.Errorf("phase %s", view.Phase)
	}
	close(release)
	waitFor(t, func() bool { return len(saveFiles(t, &sv.opt)) == 2 })
}

// TestFullDisk: the game goes on unsaved, and is saved when there is room again.
func TestFullDisk(t *testing.T) {
	t.Parallel()
	opt := savingOptions(t)
	sv := serveSaving(t, opt)
	refused := make(chan struct{}, 1)
	sv.setWrite(func(string, []byte) error {
		select {
		case refused <- struct{}{}:
		default:
		}
		return errDisk
	})
	host, _ := sv.uploadedGame(t)
	<-refused
	if files := saveFiles(t, opt); len(files) != 0 {
		t.Fatalf("saved: %v", files)
	}
	sv.setWrite(writeAtomic)
	waitFor(t, func() bool { return len(saveFiles(t, opt)) == 1 })
	sv.shut(t)
	if view := serveSaving(t, opt).view(t, host); view.Seats[0].Score != 700 {
		t.Errorf("score %d", view.Seats[0].Score)
	}
}

func TestUnusableSaveDir(t *testing.T) {
	t.Parallel()
	opt := savingOptions(t)
	if err := os.WriteFile(opt.SaveDir, nil, saveFilePerm); err != nil {
		t.Fatal(err)
	}
	sv := serveSaving(t, opt)
	host, _ := sv.uploadedGame(t)
	waitFor(t, func() bool {
		sv.saves.mu.Lock()
		defer sv.saves.mu.Unlock()
		return sv.saves.failing
	})
	if view := sv.view(t, host); view.Phase != entity.PhaseQuestion {
		t.Errorf("phase %s", view.Phase)
	}
}

// TestFailedWriteKeepsOldFile: what was saved before stays whole.
func TestFailedWriteKeepsOldFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "a.json")
	if err := writeAtomic(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+saveTempExt, saveDirPerm); err != nil { // cannot be opened for writing
		t.Fatal(err)
	}
	if err := writeAtomic(path, []byte("new")); err == nil {
		t.Error("no error")
	}
	f, err := os.Open(path) //nolint:gosec // G304: путь во временной папке самого теста
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(f)
	if err = errors.Join(err, f.Close()); err != nil || string(got) != "old" {
		t.Errorf("file = %q, %v", got, err)
	}
	if err := writeAtomic(filepath.Join(dir, "none", "a.json"), nil); err == nil {
		t.Error("written to a folder that is not there")
	}
}

func TestSyncDir(t *testing.T) {
	t.Parallel()
	if err := syncDir(t.TempDir()); err != nil {
		t.Error(err)
	}
	if err := syncDir(filepath.Join(t.TempDir(), "none")); err == nil && runtime.GOOS != "windows" {
		t.Error("no error for a folder that is not there")
	}
}

// TestSaveThatCannotBeRemoved: the pack of a closed room stays as long as its
// save does, and both go as soon as the disk allows it.
func TestSaveThatCannotBeRemoved(t *testing.T) {
	t.Parallel()
	opt := savingOptions(t)
	opt.RoomIdleTTL = time.Nanosecond
	first := serveSaving(t, opt)
	refuse := func(string) error { return errDisk }
	first.setRemove(refuse)
	host, _ := first.uploadedGame(t)
	waitFor(t, func() bool { return len(saveFiles(t, opt)) == 1 })
	first.sweep(time.Now())
	if code := call(t, http.MethodGet, first.url+"/api/rooms/"+host.RoomID, nil, nil); code != http.StatusNotFound {
		t.Errorf("closed room: %d", code)
	}
	first.shut(t)
	if saves, packs := len(saveFiles(t, opt)), len(uploadFiles(t, first.Server)); saves != 1 || packs != 1 {
		t.Fatalf("%d saves and %d packs, want both to stay", saves, packs)
	}

	second := serveSaving(t, opt) // the save is there, so the room is back, whole
	second.setRemove(refuse)
	second.sweep(time.Now())
	second.setRemove(removeSave)
	waitFor(t, func() bool { return len(saveFiles(t, opt)) == 0 && len(uploadFiles(t, second.Server)) == 0 })
	second.shut(t)
}

// TestStuckDiskDoesNotHoldShutdown: a write that never ends costs the last
// seconds of the game, not the time limit.
func TestStuckDiskDoesNotHoldShutdown(t *testing.T) {
	t.Parallel()
	const limit = 400 * time.Millisecond
	opt := savingOptions(t)
	opt.Timeouts.Shutdown = limit
	sv := serveSaving(t, opt)
	host, _ := sv.uploadedGame(t)
	waitFor(t, func() bool { return len(saveFiles(t, opt)) == 1 })
	stuck, release := make(chan struct{}, 1), make(chan struct{})
	sv.setWrite(func(string, []byte) error {
		select {
		case stuck <- struct{}{}:
		default:
		}
		<-release
		return errDisk
	})
	defer close(release)
	sv.act(t, host, entity.Action{Type: entity.ActionPause})
	<-stuck

	start := time.Now()
	sv.stop()
	if err := sv.wait(t, 5*time.Second); !errors.Is(err, errSaveStuck) {
		t.Errorf("Serve = %v, want %v", err, errSaveStuck)
	}
	if took := time.Since(start); took > 3*limit {
		t.Errorf("stopped after %v, want %v", took, limit)
	}
	if saves, packs := len(saveFiles(t, opt)), len(uploadFiles(t, sv.Server)); saves != 1 || packs != 1 {
		t.Errorf("%d saves and %d packs left, want the game to be there after a restart", saves, packs)
	}
}
