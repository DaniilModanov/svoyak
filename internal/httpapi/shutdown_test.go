package httpapi

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/usecase/game"
)

// serving is a server under Serve, as in production.
type serving struct {
	*Server

	url    string
	stop   func()
	result chan error
}

func serve(t *testing.T, opt *Options) *serving {
	t.Helper()
	s, _ := newTestServer(t, opt)
	ln := listen(t)
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	sv := &serving{Server: s, url: "http://" + ln.Addr().String(), stop: stop, result: make(chan error, 1)}
	go func() {
		defer close(sv.result)
		sv.result <- s.Serve(ctx, ln)
	}()
	return sv
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

// wait returns what Serve did, which must not take longer than limit.
func (sv *serving) wait(t *testing.T, limit time.Duration) error {
	t.Helper()
	select {
	case err := <-sv.result:
		return err
	case <-time.After(limit):
		t.Fatalf("still running after %v", limit)
		return nil
	}
}

// TestShutdownCutsSlowRequests: an upload that never ends and a download
// nobody reads are cut off within the limit, and leave no files.
func TestShutdownCutsSlowRequests(t *testing.T) {
	t.Parallel()
	const limit = 2 * time.Second
	sv := serve(t, &Options{Timeouts: Timeouts{Shutdown: limit}})
	big := make([]byte, 32<<20) // more than the sockets hold
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	writePack(t, filepath.Join(sv.opt.PacksDir, "big.siq"), packFile{"Video/big.mp4", 0, big})
	room := createRoomWith(t, sv.url, "big.siq")
	logo, err := url.Parse(memberLogoURL(t, sv.Server, room))
	if err != nil {
		t.Fatal(err)
	}
	q := logo.Query()
	q.Set("p", "Video/big.mp4")
	media := sv.url + logo.Path + "?" + q.Encode()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, media, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	video, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, video)
	if video.StatusCode != http.StatusOK {
		t.Fatalf("media: %d", video.StatusCode)
	}

	giveUp := startEndlessUpload(t, sv.url)
	waitFor(t, func() bool { return len(uploadFiles(t, sv.Server)) == 1 })

	start := time.Now()
	sv.stop()
	if err := sv.wait(t, 5*limit); err != nil {
		t.Errorf("Serve = %v, want a clean stop", err)
	}
	if took := time.Since(start); took < limit/2 || took > 2*limit {
		t.Errorf("stopped after %v, want requests to get most of %v", took, limit)
	}
	if err := giveUp(); err == nil {
		t.Error("the endless upload was answered")
	}
	if files := uploadFiles(t, sv.Server); len(files) != 0 {
		t.Errorf("uploads left: %v", files)
	}
	if _, err := io.Copy(io.Discard, video.Body); err == nil {
		t.Error("the download was not cut off")
	}
}

// startEndlessUpload sends the beginning of a pack and then nothing. giveUp
// ends the request and returns its error.
func startEndlessUpload(t *testing.T, base string) (giveUp func() error) {
	t.Helper()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/api/packs", pr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	done := make(chan error, 1)
	go func() {
		resp, doErr := http.DefaultClient.Do(req)
		if doErr == nil {
			doErr = resp.Body.Close()
		}
		done <- doErr
	}()
	part, err := mw.CreateFormFile("file", "endless.siq")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("PK")); err != nil {
		t.Fatal(err)
	}
	return func() error {
		// The Go client reports a closed connection only when the body ends.
		if err := pw.CloseWithError(io.ErrUnexpectedEOF); err != nil {
			t.Error(err)
		}
		return <-done
	}
}

// TestShutdownStopsRooms: rooms, their timers and packs are gone, and a late
// request is refused instead of finding a half-closed server.
func TestShutdownStopsRooms(t *testing.T) {
	t.Parallel()
	cfg := entity.DefaultConfig()
	cfg.IntroTime = 50 * time.Millisecond
	sv := serve(t, &Options{Game: cfg})
	pack := testPackBytes(t)
	if code, _ := uploadPack(t, sv.url, pack); code != http.StatusOK { // no room takes it
		t.Fatalf("upload: %d", code)
	}
	_, info := uploadPack(t, sv.url, pack)
	if code := createWith(t, sv.url, info.ID); code != http.StatusOK {
		t.Fatalf("create: %d", code)
	}
	host := createRoom(t, sv.url)
	joinRoom(t, sv.url, host.RoomID, annaName)
	sv.mu.RLock()
	room := sv.rooms[host.RoomID]
	sv.mu.RUnlock()

	sv.stop()
	if err := sv.wait(t, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if files := uploadFiles(t, sv.Server); len(files) != 0 {
		t.Errorf("uploads left: %v", files)
	}
	if err := room.Do(room.ClientByToken(host.Token), game.Action{Type: game.ActionStart}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * cfg.IntroTime)
	if phase := room.Info().Phase; phase != entity.PhaseRoundIntro {
		t.Errorf("phase = %s: a timer of a closed room has fired", phase)
	}
	w := httptest.NewRecorder()
	sv.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/rooms", http.NoBody))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("late request: %d, want 503", w.Code)
	}
}

// TestShutdownReportsStuckRequest: a handler that ignores its closed
// connection does not hold the server past the limit, but it is an error.
func TestShutdownReportsStuckRequest(t *testing.T) {
	t.Parallel()
	sv := serve(t, &Options{Timeouts: Timeouts{Shutdown: 200 * time.Millisecond}})
	sv.requests.enter()
	sv.stop()
	if err := sv.wait(t, 5*time.Second); !errors.Is(err, errStillRunning) {
		t.Errorf("Serve = %v, want %v", err, errStillRunning)
	}
}

// TestServeFailure: the server cleans up after a failure too, and reports it.
func TestServeFailure(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{})
	if code, _ := uploadPack(t, ts.URL, testPackBytes(t)); code != http.StatusOK {
		t.Fatalf("upload: %d", code)
	}
	ln := listen(t)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Serve(t.Context(), ln); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Serve = %v, want %v", err, net.ErrClosed)
	}
	if files := uploadFiles(t, s); len(files) != 0 {
		t.Errorf("uploads left: %v", files)
	}
}
