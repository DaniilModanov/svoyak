package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"svoyak/game"
)

func testPackBytes(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	writeTestPack(t, dir)
	b, err := os.ReadFile(filepath.Join(dir, "test.siq"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// uploadPack posts data as a .siq file and returns the status and response.
func uploadPack(t *testing.T, base string, data []byte) (int, PackInfo) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "my.siq")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(base+"/api/packs", mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var info PackInfo
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode, info
}

func createWith(t *testing.T, base, packID string) (int, joinResp) {
	t.Helper()
	var res joinResp
	code := call(t, "POST", base+"/api/rooms", createReq{UserName: "Ведущий", PackID: packID, Role: game.RoleShowman}, &res)
	return code, res
}

func uploadFiles(t *testing.T, s *Server) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(s.opt.UploadDir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestUploadBelongsToOneRoom(t *testing.T) {
	s, ts := newTestServer(t, Options{})
	code, info := uploadPack(t, ts.URL, testPackBytes(t))
	if code != http.StatusOK {
		t.Fatalf("upload: %d", code)
	}
	if !strings.HasPrefix(info.ID, "u-") || len(info.ID) != 2+32 {
		t.Errorf("upload ID %q: want u- and 128 random bits", info.ID)
	}

	var list []PackInfo
	call(t, "GET", ts.URL+"/api/packs", nil, &list)
	for _, p := range list {
		if p.ID == info.ID || p.Uploaded {
			t.Fatalf("uploaded pack is in the shared list: %+v", list)
		}
	}

	if code, _ := createWith(t, ts.URL, info.ID); code != http.StatusOK {
		t.Fatalf("create room with upload: %d", code)
	}
	if code, _ := createWith(t, ts.URL, info.ID); code != http.StatusBadRequest {
		t.Fatalf("second room on the same upload: %d, want 400", code)
	}
	if n := len(uploadFiles(t, s)); n != 1 {
		t.Fatalf("%d upload files, want 1", n)
	}
}

func TestClosedRoomFreesUpload(t *testing.T) {
	s, ts := newTestServer(t, Options{RoomIdleTTL: time.Nanosecond})
	_, info := uploadPack(t, ts.URL, testPackBytes(t))
	if code, _ := createWith(t, ts.URL, info.ID); code != http.StatusOK {
		t.Fatalf("create: %d", code)
	}
	createRoom(t, ts.URL) // a room on a shared library pack

	s.sweep(time.Now())

	if files := uploadFiles(t, s); len(files) != 0 {
		t.Fatalf("upload not deleted after its room closed: %v", files)
	}
	s.mu.RLock()
	n := len(s.rooms)
	s.mu.RUnlock()
	if n != 0 {
		t.Fatalf("%d rooms left after sweep", n)
	}
	// The library pack stays usable for new rooms.
	if code, _ := createWith(t, ts.URL, libraryPackID(t, ts.URL)); code != http.StatusOK {
		t.Fatalf("library pack broken after its room closed: %d", code)
	}
}

func libraryPackID(t *testing.T, base string) string {
	t.Helper()
	var list []PackInfo
	call(t, "GET", base+"/api/packs", nil, &list)
	if len(list) == 0 {
		t.Fatal("no library packs")
	}
	return list[0].ID
}

func TestUnusedUploadExpires(t *testing.T) {
	s, ts := newTestServer(t, Options{UploadTTL: time.Minute})
	_, info := uploadPack(t, ts.URL, testPackBytes(t))

	s.sweep(time.Now()) // too early
	if len(uploadFiles(t, s)) != 1 {
		t.Fatal("upload deleted before its TTL")
	}
	s.sweep(time.Now().Add(2 * time.Minute))
	if files := uploadFiles(t, s); len(files) != 0 {
		t.Fatalf("expired upload not deleted: %v", files)
	}
	if code, _ := createWith(t, ts.URL, info.ID); code != http.StatusBadRequest {
		t.Fatalf("room on an expired upload: %d, want 400", code)
	}
}

func TestUploadLimits(t *testing.T) {
	pack := testPackBytes(t)

	_, ts := newTestServer(t, Options{MaxUploads: 1})
	if code, _ := uploadPack(t, ts.URL, pack); code != http.StatusOK {
		t.Fatalf("first upload: %d", code)
	}
	if code, _ := uploadPack(t, ts.URL, pack); code != http.StatusServiceUnavailable {
		t.Fatalf("upload over MaxUploads: %d, want 503", code)
	}

	s2, ts2 := newTestServer(t, Options{MaxUpload: int64(len(pack))}) // multipart overhead pushes it over
	if code, _ := uploadPack(t, ts2.URL, pack); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("upload over MaxUpload: %d, want 413", code)
	}
	if files := uploadFiles(t, s2); len(files) != 0 {
		t.Fatalf("partial upload left on disk: %v", files)
	}
}

func TestStartupRemovesOldUploads(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "u-0123.siq")
	keep := filepath.Join(dir, "notes.txt")
	for _, f := range []string{old, keep} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := NewPackStore(t.TempDir(), dir, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("old upload kept: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("unrelated file removed: %v", err)
	}
}
