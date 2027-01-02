package httpapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/usecase/game"
)

func isReplaced(st *openStream) bool {
	select {
	case <-st.replaced:
		return true
	default:
		return false
	}
}

func TestStreamsPerClient(t *testing.T) {
	t.Parallel()
	s := newStreams(&Limits{StreamsPerClient: 2, StreamsPerAddr: 10, Streams: 10})
	anna, boris := &game.Client{}, &game.Client{}
	first, second, other := s.enter(anna, addrN(1)), s.enter(anna, addrN(1)), s.enter(boris, addrN(1))
	third := s.enter(anna, addrN(1))
	if third == nil || !isReplaced(first) || isReplaced(second) || isReplaced(other) || isReplaced(third) {
		t.Fatal("the newest stream must take the place of the client's oldest, and of nobody else's")
	}
	s.leave(second)
	s.enter(anna, addrN(1))
	if isReplaced(third) {
		t.Error("a stream was replaced although another one had left")
	}
}

// TestReplacedStreamsStillCount: a client who opens streams and does not read
// them cannot get more connections than the address may have.
func TestReplacedStreamsStillCount(t *testing.T) {
	t.Parallel()
	s := newStreams(&Limits{StreamsPerClient: 1, StreamsPerAddr: 3, Streams: 5})
	anna := &game.Client{}
	open := make([]*openStream, 0, 5)
	for range 3 {
		open = append(open, s.enter(anna, addrN(1)))
	}
	if s.enter(anna, addrN(1)) != nil {
		t.Error("more streams than the address may have")
	}
	for i := range 2 {
		open = append(open, s.enter(&game.Client{}, addrN(2+i)))
	}
	if s.enter(&game.Client{}, addrN(9)) != nil {
		t.Error("more streams than the server may have")
	}
	for _, st := range open {
		s.leave(st)
	}
	if s.total != 0 || len(s.addrs) != 0 || len(s.clients) != 0 {
		t.Errorf("left behind: %d streams, %d addresses, %d clients", s.total, len(s.addrs), len(s.clients))
	}
}

// TestStreamLimitsOverHTTP: one address runs out, another plays on, and a
// closed page makes room for the next one.
func TestStreamLimitsOverHTTP(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{ClientIPHeader: testIPHeader, Limits: Limits{StreamsPerAddr: 2}})
	link, cookie := streamAccess(t, ts.URL, createRoom(t, ts.URL))
	open := func(ctx context.Context, ip string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		req.Header.Set(testIPHeader, ip)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { closeBody(t, resp) })
		return resp
	}
	ctx, closePages := context.WithCancel(t.Context())
	defer closePages()
	for range 2 {
		if resp := open(ctx, homeA); resp.StatusCode != http.StatusOK { //nolint:bodyclose // закрывает open
			t.Fatalf("page of a home: %d", resp.StatusCode)
		}
	}
	refused := open(t.Context(), homeA) //nolint:bodyclose // закрывает open
	wantTooMany(t, refused.StatusCode, refused.Header)
	if resp := open(ctx, homeB); resp.StatusCode != http.StatusOK { //nolint:bodyclose // закрывает open
		t.Errorf("another home: %d", resp.StatusCode)
	}
	closePages()
	waitFor(t, func() bool {
		s.streams.mu.Lock()
		defer s.streams.mu.Unlock()
		return s.streams.total == 0
	})
	if resp := open(t.Context(), homeA); resp.StatusCode != http.StatusOK { //nolint:bodyclose // закрывает open
		t.Errorf("after the pages were closed: %d", resp.StatusCode)
	}
}

// TestReconnectReplacesOldStream: the page a sleeping phone left behind goes
// away, told not to hurry back, and the new one works.
func TestReconnectReplacesOldStream(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t, &Options{Limits: Limits{StreamsPerClient: 1}})
	link, cookie := streamAccess(t, ts.URL, createRoom(t, ts.URL))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	old := openEvents(ctx, t, link, cookie)
	fresh := openEvents(ctx, t, link, cookie)
	got, err := io.ReadAll(old)
	if err != nil || !strings.HasSuffix(string(got), replacedEvent) {
		t.Errorf("old stream: %v, ends with %q", err, got[max(0, len(got)-40):])
	}
	if _, err := io.ReadFull(fresh, make([]byte, len("data: {"))); err != nil {
		t.Errorf("new stream: %v", err)
	}
}

// TestRoomOfStrangersCloses: open pages do not keep a room where nobody
// plays, and closing it ends their streams and deletes the upload.
func TestRoomOfStrangersCloses(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{RoomIdleTTL: time.Nanosecond, RoomQuiet: time.Nanosecond})
	_, info := uploadPack(t, ts.URL, testPackBytes(t))
	var member joinResp
	req := createReq{UserName: showmanName, PackID: info.ID, Role: entity.RoleShowman}
	if code := call(t, http.MethodPost, ts.URL+"/api/rooms", req, &member); code != http.StatusOK {
		t.Fatalf("create: %d", code)
	}
	link, cookie := streamAccess(t, ts.URL, member)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	body := openEvents(ctx, t, link, cookie)
	time.Sleep(time.Millisecond)

	s.sweep(time.Now())
	if _, err := io.Copy(io.Discard, body); err != nil {
		t.Errorf("the stream of a closed room did not end: %v", err)
	}
	if files := uploadFiles(t, s); len(files) != 0 {
		t.Errorf("the pack is still stored: %v", files)
	}
}

func TestActionsLimitedPerAddress(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t, &Options{
		ClientIPHeader: testIPHeader, Limits: Limits{Action: Rate{Burst: 3, Every: time.Hour}},
	})
	room := createRoom(t, ts.URL)
	act := func(ip string) (int, http.Header) {
		return request(t, caller{token: room.Token, ip: ip}, http.MethodPost,
			ts.URL+"/api/rooms/"+room.RoomID+"/action", entity.Action{Type: entity.ActionChat, Text: "!"}, nil)
	}
	for range 3 {
		if code, _ := act(homeA); code != http.StatusOK {
			t.Fatalf("within the limit: %d", code)
		}
	}
	code, header := act(homeA)
	wantTooMany(t, code, header)
	if code, _ := act(homeB); code != http.StatusOK {
		t.Errorf("another home: %d", code)
	}
}

func TestCallsLimitedPerAddress(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t, &Options{
		ClientIPHeader: testIPHeader, Limits: Limits{Call: Rate{Burst: 2, Every: time.Hour}},
	})
	for range 2 {
		if code := callAs(t, caller{ip: homeA}, http.MethodGet, ts.URL+"/api/rooms", nil, nil); code != http.StatusOK {
			t.Fatalf("within the limit: %d", code)
		}
	}
	code, header := request(t, caller{ip: homeA}, http.MethodGet, ts.URL+"/api/rooms/none", nil, nil)
	wantTooMany(t, code, header)
	if code := callAs(t, caller{ip: homeB}, http.MethodGet, ts.URL+"/api/rooms", nil, nil); code != http.StatusOK {
		t.Errorf("another home: %d", code)
	}
}

// TestDefaultLimitsFitOneHome: a full table behind one router, where all
// press the button as fast as they can and phones keep coming back.
func TestDefaultLimitsFitOneHome(t *testing.T) {
	t.Parallel()
	const (
		people  = 12 + 1 // players and the showman
		presses = 8      // per second, by everybody at once
		seconds = 5
	)
	limits := DefaultLimits()
	actions, start := newLimiter(limits.Action, 10), time.Now()
	for i := range people * presses * seconds {
		at := start.Add(time.Duration(i/people) * time.Second / presses)
		if wait := actions.take(addrN(1), at); wait != 0 {
			t.Fatalf("press %d refused for %v", i, wait)
		}
	}
	open := newStreams(&limits)
	for range people {
		c := &game.Client{}
		for range limits.StreamsPerClient { // the last one after three dropped connections
			if open.enter(c, addrN(1)) == nil {
				t.Fatal("a page of a full table refused")
			}
		}
	}
}
