package httpapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/usecase/game"
)

const (
	testHostKey  = "abcde-fghjk-mnpqr-stuvw"
	wrongHostKey = "wrong-wrong-wrong"
)

// withKey makes a request with a host key and returns the status and headers.
func withKey(t *testing.T, key, ip, method, url string, body io.Reader) (code int, header http.Header) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set(hostKeyHeader, key)
	}
	if ip != "" {
		req.Header.Set(testIPHeader, ip)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp)
	return resp.StatusCode, resp.Header
}

// hostRoom puts a room on the server as its owner would with the key.
func hostRoom(t *testing.T, s *Server) *game.Room {
	t.Helper()
	list := s.packs.List()
	if len(list) == 0 {
		t.Fatal("no library packs")
	}
	pack, err := s.packs.Take(list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	room := game.NewRoom("Игра", "", pack, 3, entity.DefaultConfig())
	s.mu.Lock()
	s.rooms[room.ID] = room
	s.mu.Unlock()
	return room
}

// TestHostKeyGuardsHostRoutes: everything a stranger could fill the disk with
// or look around in needs the key.
func TestHostKeyGuardsHostRoutes(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{HostKey: testHostKey})
	for _, route := range []struct {
		method, path string
		accepted     int // with the right key and an empty body
	}{
		{http.MethodPost, "/api/host", http.StatusOK},
		{http.MethodGet, packsPath, http.StatusOK},
		{http.MethodPost, packsPath, http.StatusBadRequest},
		{http.MethodGet, "/api/rooms", http.StatusOK},
		{http.MethodPost, "/api/rooms", http.StatusBadRequest},
	} {
		for key, want := range map[string]int{
			"": http.StatusUnauthorized, wrongHostKey: http.StatusUnauthorized,
			testHostKey + "x": http.StatusUnauthorized, testHostKey: route.accepted,
		} {
			if code, _ := withKey(t, key, "", route.method, ts.URL+route.path, http.NoBody); code != want {
				t.Errorf("%s %s with key %q: %d, want %d", route.method, route.path, key, code, want)
			}
		}
		link := ts.URL + route.path + "?key=" + testHostKey + "&" + hostKeyHeader + "=" + testHostKey
		if code, _ := withKey(t, "", "", route.method, link, http.NoBody); code != http.StatusUnauthorized {
			t.Errorf("%s %s took the key from the URL: %d", route.method, route.path, code)
		}
	}
	if files := uploadFiles(t, s); len(files) != 0 {
		t.Errorf("refused uploads left files: %v", files)
	}
}

// TestPlayersNeedNoHostKey: an invitation is enough to play.
func TestPlayersNeedNoHostKey(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{HostKey: testHostKey, Instance: "run-1"})
	var host hostResp
	if code := call(t, http.MethodGet, ts.URL+"/api/host", nil, &host); code != http.StatusOK ||
		!host.KeyRequired || host.Instance != "run-1" {
		t.Errorf("GET /api/host: %d %+v", code, host)
	}
	room := hostRoom(t, s)
	link := ts.URL + "/api/rooms/" + room.ID
	if code := call(t, http.MethodGet, link, nil, nil); code != http.StatusOK {
		t.Errorf("room by invitation: %d", code)
	}
	member := joinRoom(t, ts.URL, room.ID, annaName)
	stream, cookie := streamAccess(t, ts.URL, member)
	if code, view := getStream(t, stream, nil, cookie); code != http.StatusOK || view.Me.Name != annaName {
		t.Errorf("event stream: %d %+v", code, view.Me)
	}
	chat := entity.Action{Type: entity.ActionChat, Text: "привет"}
	if code := callAs(t, caller{token: member.Token}, http.MethodPost, link+"/action", chat, nil); code != http.StatusOK {
		t.Errorf("action: %d", code)
	}
}

func TestNoHostKeyOnLAN(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t, &Options{})
	var host hostResp
	if code := call(t, http.MethodGet, ts.URL+"/api/host", nil, &host); code != http.StatusOK || host.KeyRequired {
		t.Errorf("GET /api/host: %d %+v", code, host)
	}
	if code, _ := uploadPack(t, ts.URL, testPackBytes(t)); code != http.StatusOK {
		t.Errorf("upload: %d", code)
	}
	createRoom(t, ts.URL)
	if code := call(t, http.MethodGet, ts.URL+"/api/rooms", nil, nil); code != http.StatusOK {
		t.Errorf("rooms: %d", code)
	}
}

// TestHostKeyGuessesLimited: guesses run out per address, the right key and
// requests without one cost nothing, and a guesser out of guesses does not
// learn that the next one is right.
func TestHostKeyGuessesLimited(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t, &Options{
		HostKey: testHostKey, ClientIPHeader: testIPHeader,
		Limits: Limits{HostKey: Rate{Burst: 2, Every: time.Hour}},
	})
	try := func(key, ip string) (int, http.Header) {
		return withKey(t, key, ip, http.MethodPost, ts.URL+"/api/host", http.NoBody)
	}
	for range 5 {
		if code, _ := try(testHostKey, homeA); code != http.StatusOK {
			t.Fatalf("right key: %d", code)
		}
		if code, _ := try("", homeA); code != http.StatusUnauthorized {
			t.Fatalf("no key: %d", code)
		}
	}
	for range 2 {
		if code, _ := try(wrongHostKey, homeA); code != http.StatusUnauthorized {
			t.Fatalf("guess: %d", code)
		}
	}
	for _, key := range []string{wrongHostKey, testHostKey} {
		code, header := try(key, homeA)
		wantTooMany(t, code, header)
	}
	if code, _ := try(testHostKey, homeB); code != http.StatusOK {
		t.Errorf("owner at another address: %d", code)
	}
}

func TestHostKeyMustBeStrong(t *testing.T) {
	t.Parallel()
	for key, ok := range map[string]bool{
		"short": false, "elevenchars": false, "twelve-chars": true, "with a space in it": false,
		"ключ-по-русски": false, "line\nbreak-in-key": false,
		strings.Repeat("k", maxHostKeyLen): true, strings.Repeat("k", maxHostKeyLen+1): false,
	} {
		err := checkHostKey(key)
		if (err == nil) != ok || (err != nil && !errors.Is(err, errHostKey)) {
			t.Errorf("checkHostKey(%q) = %v", key, err)
		}
		if err != nil && strings.Contains(err.Error(), key) {
			t.Errorf("the error shows the key: %v", err)
		}
	}
	_, err := New(&Options{PacksDir: t.TempDir(), UploadDir: t.TempDir(), HostKey: "short"})
	if !errors.Is(err, errHostKey) {
		t.Errorf("server started with a weak key: %v", err)
	}
}

// TestHostKeyNotLogged: neither right nor wrong keys reach the log.
//
//nolint:paralleltest // подменяет общий журнал
func TestHostKeyNotLogged(t *testing.T) {
	var out bytes.Buffer
	before := log.Writer()
	log.SetOutput(&out)
	defer log.SetOutput(before)
	s, ts := newTestServer(t, &Options{HostKey: testHostKey})
	for _, key := range []string{testHostKey, wrongHostKey} {
		withKey(t, key, "", http.MethodPost, ts.URL+packsPath, http.NoBody)
		withKey(t, key, "", http.MethodPost, ts.URL+"/api/rooms", http.NoBody)
	}
	s.sweep(time.Now())
	ts.Close()
	if text := out.String(); strings.Contains(text, testHostKey) || strings.Contains(text, wrongHostKey) {
		t.Errorf("key in the log: %s", text)
	}
}

// endless is an upload that never ends by itself. It counts what was taken.
type endless struct {
	ctx  context.Context //nolint:containedctx // тело запроса живёт ровно столько, сколько запрос
	sent int
}

func (e *endless) Read(p []byte) (int, error) {
	if e.ctx.Err() != nil {
		return 0, e.ctx.Err() //nolint:wrapcheck // читает только http.Client
	}
	e.sent += len(p)
	return len(p), nil
}

// TestStrangerCannotUploadThroughFunnel: the answer comes at once, while the
// stranger is still sending, and nothing is written or held.
func TestStrangerCannotUploadThroughFunnel(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{HostKey: testHostKey, ClientIPHeader: funnelIPHeader})
	stranger := newFunnelPlayer(t, ts.URL, homeA)
	for _, header := range []http.Header{{}, {hostKeyHeader: {wrongHostKey}}} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		header.Set("Content-Type", "multipart/form-data; boundary=x")
		body := &endless{ctx: ctx}
		if got := stranger.do(ctx, t, http.MethodPost, packsPath, header, body); got.code != http.StatusUnauthorized {
			t.Errorf("upload with %v: %d, want 401", header, got.code)
		}
		cancel()
	}
	if files := uploadFiles(t, s); len(files) != 0 {
		t.Errorf("files on disk: %v", files)
	}
	owner := newFunnelPlayer(t, ts.URL, homeB)
	got := owner.do(t.Context(), t, http.MethodGet, packsPath, http.Header{hostKeyHeader: {testHostKey}}, http.NoBody)
	if got.code != http.StatusOK {
		t.Errorf("owner through the tunnel: %d", got.code)
	}
}

// TestStoredUploadsCapped: all uploads together fit in MaxStored, and deleted
// ones give their space back.
func TestStoredUploadsCapped(t *testing.T) {
	t.Parallel()
	pack := testPackBytes(t)
	size := int64(len(pack))
	opt := &Options{MaxStored: 2*size + size/2, UploadTTL: time.Minute}
	s, ts := newTestServer(t, opt)
	for range 2 {
		if code, _ := uploadPack(t, ts.URL, pack); code != http.StatusOK {
			t.Fatalf("upload that fits: %d", code)
		}
	}
	code, header := uploadAs(t, caller{}, ts.URL, pack)
	wantTooMany(t, code, header)
	if n := len(uploadFiles(t, s)); n != 2 {
		t.Errorf("%d files after a refused upload, want 2", n)
	}

	s.sweep(time.Now().Add(2 * time.Minute)) // nobody has made a room with them
	if s.packs.disk.used != 0 {
		t.Errorf("%d bytes still counted after all uploads are gone", s.packs.disk.used)
	}
	if code, _ := uploadPack(t, ts.URL, pack); code != http.StatusOK {
		t.Errorf("upload after the others were deleted: %d", code)
	}
}

// TestStoredUploadsCountedAfterRestart: packs of saved games take space too.
func TestStoredUploadsCountedAfterRestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	open := func() *PackStore {
		ps, err := NewPackStore(t.TempDir(), dir, 10, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return ps
	}
	first := open()
	id := uploadPrefix + strings.Repeat("0123456789abcdef", 2)
	if err := first.saveFile(first.uploadPath(id), strings.NewReader(strings.Repeat("x", 700))); err != nil {
		t.Fatal(err)
	}
	second := open()
	second.CleanUploads(map[string]bool{id: true}, 0)
	other := uploadPrefix + strings.Repeat("fedcba9876543210", 2)
	err := second.saveFile(second.uploadPath(other), strings.NewReader(strings.Repeat("x", 400)))
	if !errors.Is(err, errNoSpace) {
		t.Errorf("over the space together with the old one: %v", err)
	}
	second.CleanUploads(nil, 0)
	if second.disk.used != 0 {
		t.Errorf("%d bytes counted in an empty folder", second.disk.used)
	}
}
