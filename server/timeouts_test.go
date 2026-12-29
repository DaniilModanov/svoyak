package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tinyTimeouts makes every global deadline far shorter than the test runs.
var tinyTimeouts = Timeouts{
	ReadHeader:  200 * time.Millisecond,
	Read:        200 * time.Millisecond,
	Write:       200 * time.Millisecond,
	Idle:        200 * time.Millisecond,
	Upload:      time.Second,
	Media:       time.Second,
	StreamWrite: 200 * time.Millisecond,
	Ping:        50 * time.Millisecond,
}

// TestEventsOutliveGlobalTimeouts: the SSE stream must keep going well past
// ReadTimeout and WriteTimeout, with heartbeats arriving.
func TestEventsOutliveGlobalTimeouts(t *testing.T) {
	_, ts := newTestServer(t, Options{Timeouts: tinyTimeouts})
	room := createRoom(t, ts.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/rooms/"+room.RoomID+"/events?token="+room.Token, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}

	const streamFor = 1200 * time.Millisecond // 6× Read/Write timeouts
	start := time.Now()
	var events, pings int
	sc := bufio.NewScanner(resp.Body)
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
		t.Errorf("pings = %d, want a heartbeat every %v", pings, tinyTimeouts.Ping)
	}
}

// TestJSONCallsStillWork: ordinary requests are unaffected by the tighter
// global timeouts, including on a reused keep-alive connection.
func TestJSONCallsStillWork(t *testing.T) {
	_, ts := newTestServer(t, Options{Timeouts: tinyTimeouts})
	room := createRoom(t, ts.URL)
	for range 3 {
		if code := call(t, "GET", ts.URL+"/api/rooms/"+room.RoomID, nil, nil); code != http.StatusOK {
			t.Fatalf("GET room: %d", code)
		}
	}
}

// TestIdleConnectionClosed: a client that opens a connection and sends
// nothing is dropped after ReadHeaderTimeout.
func TestIdleConnectionClosed(t *testing.T) {
	_, ts := newTestServer(t, Options{Timeouts: tinyTimeouts})
	conn, err := (&net.Dialer{}).Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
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
func TestEventsDisconnectNoticed(t *testing.T) {
	s, ts := newTestServer(t, Options{Timeouts: tinyTimeouts})
	room := createRoom(t, ts.URL)
	online := func() int {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.rooms[room.RoomID].Info().Online
	}

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/rooms/"+room.RoomID+"/events?token="+room.Token, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * tinyTimeouts.Read) // well past ReadTimeout
	if n := online(); n != 1 {
		t.Fatalf("online = %d while streaming, want 1", n)
	}
	cancel()
	resp.Body.Close()

	deadline := time.Now().Add(tinyTimeouts.Ping * 4)
	for online() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("participant still online %v after disconnect", tinyTimeouts.Ping*4)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestSlowUploadAllowed: a pack upload may take longer than ReadTimeout
// (but not longer than Timeouts.Upload).
func TestSlowUploadAllowed(t *testing.T) {
	_, ts := newTestServer(t, Options{Timeouts: tinyTimeouts})
	dir := t.TempDir()
	writeTestPack(t, dir)
	pack, err := os.ReadFile(filepath.Join(dir, "test.siq"))
	if err != nil {
		t.Fatal(err)
	}

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		part, err := mw.CreateFormFile("file", "slow.siq")
		if err != nil {
			pw.CloseWithError(err)
			return
		}
		// Dribble the file in over ~2× ReadTimeout.
		const chunks = 8
		step := len(pack)/chunks + 1
		for i := 0; i < len(pack); i += step {
			if _, err := part.Write(pack[i:min(i+step, len(pack))]); err != nil {
				pw.CloseWithError(err)
				return
			}
			time.Sleep(tinyTimeouts.Read / 4)
		}
		pw.CloseWithError(mw.Close())
	}()

	resp, err := http.Post(ts.URL+"/api/packs", mw.FormDataContentType(), pr)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var info PackInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || info.ID == "" {
		t.Fatalf("slow upload: %d %+v", resp.StatusCode, info)
	}
}
