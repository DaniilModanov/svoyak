package httpapi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// tinyTimeouts makes every global deadline far shorter than the test runs.
func tinyTimeouts() Timeouts {
	return Timeouts{
		ReadHeader:  200 * time.Millisecond,
		Read:        200 * time.Millisecond,
		Write:       200 * time.Millisecond,
		Idle:        200 * time.Millisecond,
		Upload:      time.Second,
		Media:       time.Second,
		MediaTotal:  time.Minute,
		StreamWrite: 200 * time.Millisecond,
		Ping:        50 * time.Millisecond,
	}
}

// openEvents connects a room member to the SSE stream until ctx is done or
// the test ends.
func openEvents(ctx context.Context, t *testing.T, link string, cookie *http.Cookie) io.Reader {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeBody(t, resp) })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	return resp.Body
}

// TestEventsOutliveGlobalTimeouts: the SSE stream must keep going well past
// ReadTimeout and WriteTimeout, with heartbeats arriving.
//
//nolint:paralleltest // проверяет таймауты в доли секунды, соседние тесты сбили бы замеры
func TestEventsOutliveGlobalTimeouts(t *testing.T) {
	_, ts := newTestServer(t, &Options{Timeouts: tinyTimeouts()})
	room := createRoom(t, ts.URL)

	link, cookie := streamAccess(t, ts.URL, room)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stream := openEvents(ctx, t, link, cookie)

	const streamFor = 1200 * time.Millisecond // 6× Read/Write timeouts
	start := time.Now()
	var events, pings int
	sc := bufio.NewScanner(stream)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for time.Since(start) < streamFor && sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "data: "):
			events++
		case line == ": ping":
			pings++
		}
	}
	if elapsed := time.Since(start); elapsed < streamFor {
		t.Fatalf("stream closed after %v (err %v), want it open past %v", elapsed, sc.Err(), streamFor)
	}
	if events == 0 {
		t.Error("no state event received")
	}
	if pings < 5 {
		t.Errorf("pings = %d, want a heartbeat every %v", pings, tinyTimeouts().Ping)
	}
}

// TestJSONCallsStillWork: ordinary requests are unaffected by the tighter
// global timeouts, including on a reused keep-alive connection.
//
//nolint:paralleltest // проверяет таймауты в доли секунды, соседние тесты сбили бы замеры
func TestJSONCallsStillWork(t *testing.T) {
	_, ts := newTestServer(t, &Options{Timeouts: tinyTimeouts()})
	room := createRoom(t, ts.URL)
	for range 3 {
		if code := call(t, http.MethodGet, ts.URL+"/api/rooms/"+room.RoomID, nil, nil); code != http.StatusOK {
			t.Fatalf("GET room: %d", code)
		}
	}
}

// TestIdleConnectionClosed: a client that opens a connection and sends
// nothing is dropped after ReadHeaderTimeout.
//
//nolint:paralleltest // проверяет таймауты в доли секунды, соседние тесты сбили бы замеры
func TestIdleConnectionClosed(t *testing.T) {
	_, ts := newTestServer(t, &Options{Timeouts: tinyTimeouts()})
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if err = conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = conn.Read(make([]byte, 1))
	if err == nil {
		t.Fatal("server sent data to a silent client")
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatalf("server kept a silent connection open for %v", time.Since(start))
	}
}

func TestTimeoutsWithDefaults(t *testing.T) {
	t.Parallel()
	got := Timeouts{Ping: time.Second}.withDefaults()
	want := DefaultTimeouts()
	want.Ping = time.Second
	if got != want {
		t.Errorf("withDefaults = %+v, want %+v", got, want)
	}
}

// TestEventsDisconnectNoticed: when a client goes away after the stream has
// outlived ReadTimeout, the server still notices promptly and the participant
// shows as offline.
//
//nolint:paralleltest // проверяет таймауты в доли секунды, соседние тесты сбили бы замеры
func TestEventsDisconnectNoticed(t *testing.T) {
	s, ts := newTestServer(t, &Options{Timeouts: tinyTimeouts()})
	room := createRoom(t, ts.URL)
	online := func() int {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.rooms[room.RoomID].Info().Online
	}

	link, cookie := streamAccess(t, ts.URL, room)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	openEvents(ctx, t, link, cookie)
	time.Sleep(4 * tinyTimeouts().Read) // well past ReadTimeout
	if n := online(); n != 1 {
		t.Fatalf("online = %d while streaming, want 1", n)
	}
	cancel()

	deadline := time.Now().Add(tinyTimeouts().Ping * 4)
	for online() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("participant still online %v after disconnect", tinyTimeouts().Ping*4)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestSlowUploadAllowed: a pack upload may take longer than ReadTimeout
// (but not longer than Timeouts.Upload).
//
//nolint:paralleltest // проверяет таймауты в доли секунды, соседние тесты сбили бы замеры
func TestSlowUploadAllowed(t *testing.T) {
	_, ts := newTestServer(t, &Options{Timeouts: tinyTimeouts()})
	pack := testPackBytes(t)

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		if err := pw.CloseWithError(dribble(mw, pack)); err != nil {
			t.Errorf("close pipe: %v", err)
		}
	}()

	var info PackInfo
	code := send(t, http.MethodPost, ts.URL+"/api/packs", mw.FormDataContentType(), pr, &info)
	if code != http.StatusOK || info.ID == "" {
		t.Fatalf("slow upload: %d %+v", code, info)
	}
}

// dribble sends the pack as a form file over ~2× ReadTimeout.
func dribble(mw *multipart.Writer, pack []byte) error {
	part, err := mw.CreateFormFile("file", "slow.siq")
	if err != nil {
		return fmt.Errorf("form file: %w", err)
	}
	const chunks = 8
	for chunk := range slices.Chunk(pack, len(pack)/chunks+1) {
		if _, err := part.Write(chunk); err != nil {
			return fmt.Errorf("write chunk: %w", err)
		}
		time.Sleep(tinyTimeouts().Read / 4)
	}
	if err := mw.Close(); err != nil {
		return fmt.Errorf("close form: %w", err)
	}
	return nil
}
