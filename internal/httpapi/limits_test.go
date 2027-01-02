package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"sync"
	"testing"
	"time"

	"svoyak/internal/entity"
)

func wantTooMany(t *testing.T, code int, header http.Header) {
	t.Helper()
	if code != http.StatusTooManyRequests {
		t.Errorf("status %d, want 429", code)
	}
	if s, err := strconv.Atoi(header.Get("Retry-After")); err != nil || s < 1 {
		t.Errorf("Retry-After = %q, want seconds", header.Get("Retry-After"))
	}
}

// waitFor polls until ok or a few seconds pass.
func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
	}
}

func addrN(n int) clientAddr {
	ip := netip.AddrFrom4([4]byte{10})
	for range n {
		ip = ip.Next()
	}
	return netip.PrefixFrom(ip, ip.BitLen())
}

func TestLimiterRefills(t *testing.T) {
	t.Parallel()
	l := newLimiter(Rate{Burst: 2, Every: time.Minute}, 10)
	now := time.Now()
	a := addrN(1)
	for range 2 {
		if wait := l.take(a, now); wait != 0 {
			t.Fatalf("within the burst: wait %v", wait)
		}
	}
	if wait := l.take(a, now.Add(20*time.Second)); wait != 40*time.Second {
		t.Errorf("over the burst: wait %v, want 40s", wait)
	}
	if wait := l.take(addrN(2), now); wait != 0 {
		t.Errorf("another address: wait %v", wait)
	}
	if wait := l.take(a, now.Add(time.Minute)); wait != 0 {
		t.Errorf("after the wait: %v", wait)
	}
	l.refund(a)
	if wait := l.take(a, now.Add(time.Minute)); wait != 0 {
		t.Errorf("after a refund: %v", wait)
	}
}

func TestLimiterSharedAddressIsLooser(t *testing.T) {
	t.Parallel()
	l := newLimiter(Rate{Burst: 3, Every: time.Minute}, 10)
	now := time.Now()
	n := 0
	for l.take(clientAddr{}, now) == 0 {
		n++
	}
	if n != 3*sharedFactor {
		t.Errorf("shared burst = %d, want %d", n, 3*sharedFactor)
	}
}

// TestLimiterMemoryBounded: a flood of addresses neither grows the map nor
// frees an address that keeps hitting its limit.
func TestLimiterMemoryBounded(t *testing.T) {
	t.Parallel()
	const kept = 100
	l := newLimiter(Rate{Burst: 1, Every: time.Hour}, kept)
	now := time.Now()
	active := netip.MustParsePrefix("192.168.0.0/32")
	l.take(active, now)
	for i := range 50 * kept {
		if wait := l.take(addrN(i), now); wait != 0 {
			t.Fatalf("new address refused: %v", wait)
		}
		if i%(kept/2) == 0 && l.take(active, now) == 0 {
			t.Fatal("active address forgotten")
		}
	}
	if len(l.buckets) != kept || l.recent.Len() != kept {
		t.Errorf("%d buckets, %d in the list, want %d", len(l.buckets), l.recent.Len(), kept)
	}
}

func TestClientAddr(t *testing.T) {
	t.Parallel()
	const (
		local, lan        = "127.0.0.1:5000", "192.168.1.7:5000"
		player, forged    = "1.1.1.1", "6.6.6.6"
		playerNet, lanNet = player + "/32", "192.168.1.7/32"
	)
	const xff = "X-Forwarded-For"
	for _, c := range []struct {
		name, header, peer string
		sent               []string // values of X-Forwarded-For
		want               string   // "" = shared
	}{
		{"direct", "", lan, nil, lanNet},
		{"header is not trusted by default", "", lan, []string{player}, lanNet},
		{"header is not trusted by default, tunnel", "", local, []string{player}, ""},
		{"tunnel", xff, local, []string{player}, playerNet},
		{"forged by a direct client", xff, lan, []string{player}, lanNet},
		{"forged through the tunnel", xff, local, []string{forged + ", " + player}, playerNet},
		{"forged in a separate line", xff, local, []string{forged, player}, playerNet},
		{"no header", xff, local, nil, ""},
		{"garbage", xff, local, []string{"unknown"}, ""},
		{"another proxy on this computer", xff, local, []string{"127.0.0.1"}, ""},
		{"IPv6 home", xff, "[::1]:5000", []string{"2001:db8:1:2:3:4:5:6"}, "2001:db8:1:2::/64"},
		{"IPv4 in IPv6", xff, "[::ffff:127.0.0.1]:5000", []string{"::ffff:1.1.1.1"}, playerNet},
		{"link-local", "", "[fe80::1%en0]:5000", nil, "fe80::/64"},
		{"no address", "", "pipe", nil, ""},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody)
		r.RemoteAddr = c.peer
		for _, v := range c.sent {
			r.Header.Add(xff, v)
		}
		want := clientAddr{}
		if c.want != "" {
			want = netip.MustParsePrefix(c.want)
		}
		addrs := &clientAddrs{header: c.header, proxies: loopbackProxies()}
		if got := addrs.of(r); got != want {
			t.Errorf("%s: %v, want %v", c.name, got, want)
		}
	}
}

// TestRequestLimits: each limit refuses one address with 429 and leaves the
// others alone.
func TestRequestLimits(t *testing.T) {
	t.Parallel()
	const burst = 3
	rate := Rate{Burst: burst, Every: time.Hour}
	joinAs := func(password string) func(*testing.T, string, joinResp, caller) (int, http.Header) {
		return func(t *testing.T, base string, room joinResp, who caller) (int, http.Header) {
			t.Helper()
			req := joinReq{UserName: "Игрок", Role: entity.RolePlayer, Password: password}
			return request(t, who, http.MethodPost, base+"/api/rooms/"+room.RoomID+"/join", req, nil)
		}
	}
	for name, c := range map[string]struct {
		limits  Limits
		allowed int // status before the limit
		do      func(*testing.T, string, joinResp, caller) (int, http.Header)
	}{
		"join":     {Limits{Join: rate}, http.StatusOK, joinAs(lockWord)},
		"password": {Limits{Password: rate}, http.StatusForbidden, joinAs("не то")},
		"create": {
			Limits{Create: rate},
			http.StatusBadRequest,
			func(t *testing.T, base string, _ joinResp, who caller) (int, http.Header) {
				t.Helper()
				return request(t, who, http.MethodPost, base+"/api/rooms", createReq{PackID: "нет"}, nil)
			},
		},
		"upload": {
			Limits{Upload: rate},
			http.StatusBadRequest,
			func(t *testing.T, base string, _ joinResp, who caller) (int, http.Header) {
				t.Helper()
				return uploadAs(t, who, base, []byte("не архив"))
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, ts := newTestServer(t, &Options{ClientIPHeader: testIPHeader, Limits: c.limits})
			room := createLocked(t, ts.URL, lockWord)
			first, second := caller{ip: homeA}, caller{ip: homeB}
			for range burst {
				if code, _ := c.do(t, ts.URL, room, first); code != c.allowed {
					t.Fatalf("within the limit: %d, want %d", code, c.allowed)
				}
			}
			code, header := c.do(t, ts.URL, room, first)
			wantTooMany(t, code, header)
			if code, _ := c.do(t, ts.URL, room, second); code != c.allowed {
				t.Errorf("another address: %d, want %d", code, c.allowed)
			}
		})
	}
}

// createLocked creates a room with a password on the library pack.
func createLocked(t *testing.T, base, password string) joinResp {
	t.Helper()
	var res joinResp
	req := createReq{UserName: showmanName, Password: password, PackID: libraryPackID(t, base), Role: entity.RoleShowman}
	if code := call(t, http.MethodPost, base+"/api/rooms", req, &res); code != http.StatusOK {
		t.Fatalf("create: %d", code)
	}
	return res
}

func uploadAs(t *testing.T, who caller, base string, data []byte) (code int, header http.Header) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "my.siq")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = mw.Close(); err != nil {
		t.Fatal(err)
	}
	return sendAs(t, who, http.MethodPost, base+"/api/packs", mw.FormDataContentType(), &body, nil)
}

// TestCorrectPasswordIsNotAGuess: entering a locked room costs no guesses, and
// once they are spent even the right password waits, so a guesser learns nothing.
func TestCorrectPasswordIsNotAGuess(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t, &Options{
		ClientIPHeader: testIPHeader, Limits: Limits{Password: Rate{Burst: 1, Every: time.Hour}},
	})
	locked, open := createLocked(t, ts.URL, lockWord), createLocked(t, ts.URL, "")
	join := func(room joinResp, password string) int {
		return callAs(t, caller{ip: homeA}, http.MethodPost, ts.URL+"/api/rooms/"+room.RoomID+"/join",
			joinReq{UserName: "Игрок", Password: password}, nil)
	}
	for _, step := range []struct {
		room     joinResp
		password string
		want     int
	}{
		{locked, lockWord, http.StatusOK},
		{locked, lockWord, http.StatusOK},
		{locked, "не то", http.StatusForbidden},
		{locked, lockWord, http.StatusTooManyRequests},
		{open, "", http.StatusOK},
	} {
		if code := join(step.room, step.password); code != step.want {
			t.Errorf("password %q: %d, want %d", step.password, code, step.want)
		}
	}
}

// TestGroupFitsDefaultLimits: a full table behind one router, everybody
// mistyping the password once, some coming back, does not notice the limits.
func TestGroupFitsDefaultLimits(t *testing.T) {
	t.Parallel()
	for name, who := range map[string]caller{"one home": {ip: homeA}, "no address known": {}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, ts := newTestServer(t, &Options{ClientIPHeader: testIPHeader})
			room := createLocked(t, ts.URL, lockWord)
			link := ts.URL + "/api/rooms/" + room.RoomID + "/join"
			for i := range 16 {
				req := joinReq{UserName: fmt.Sprintf("Игрок %d", i), Role: entity.RolePlayer}
				req.Password = "тайно"
				if code := callAs(t, who, http.MethodPost, link, req, nil); code != http.StatusForbidden {
					t.Fatalf("person %d, wrong password: %d", i, code)
				}
				req.Password = lockWord
				if code := callAs(t, who, http.MethodPost, link, req, nil); code != http.StatusOK {
					t.Fatalf("person %d: %d", i, code)
				}
			}
		})
	}
}

func TestActiveRoomLimits(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{
		ClientIPHeader: testIPHeader, RoomIdleTTL: time.Nanosecond,
		Limits: Limits{Rooms: 3, RoomsPerAddr: 2},
	})
	packID := libraryPackID(t, ts.URL)
	create := func(ip string) (int, http.Header) {
		req := createReq{UserName: showmanName, PackID: packID, Role: entity.RoleShowman}
		return request(t, caller{ip: ip}, http.MethodPost, ts.URL+"/api/rooms", req, nil)
	}

	// Simultaneous requests must not slip past the limit together.
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for range 6 {
		wg.Go(func() {
			code, _ := create(homeA)
			mu.Lock()
			defer mu.Unlock()
			codes[code]++
		})
	}
	wg.Wait()
	if codes[http.StatusOK] != 2 || codes[http.StatusTooManyRequests] != 4 {
		t.Fatalf("one address: %v, want 2 rooms and 4 refusals", codes)
	}
	if code, _ := create(homeB); code != http.StatusOK {
		t.Fatalf("another address: %d", code)
	}
	code, header := create(homeB) // its own limit is not reached, the server's is
	wantTooMany(t, code, header)

	s.sweep(time.Now()) // the rooms are empty
	if code, _ := create(homeA); code != http.StatusOK {
		t.Errorf("after the rooms are gone: %d", code)
	}
}

// TestRefusedRoomKeepsUpload: a refused room must not cost the uploaded pack.
func TestRefusedRoomKeepsUpload(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{RoomIdleTTL: time.Nanosecond, Limits: Limits{Rooms: 1}})
	createRoom(t, ts.URL)
	_, info := uploadPack(t, ts.URL, testPackBytes(t))
	if code := createWith(t, ts.URL, info.ID); code != http.StatusTooManyRequests {
		t.Fatalf("over the limit: %d", code)
	}
	s.sweep(time.Now())
	if code := createWith(t, ts.URL, info.ID); code != http.StatusOK {
		t.Errorf("same upload later: %d", code)
	}
}

// TestSimultaneousUploads: slow uploads from one address cannot take all the
// places, and a refused big file still gets a readable answer.
func TestSimultaneousUploads(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{ClientIPHeader: testIPHeader, Limits: Limits{UploadsPerAddr: 1}})
	addr := netip.MustParsePrefix(homeA + "/32")
	if s.uploading.enter(addr) == nil { // an upload that never ends
		t.Fatal("first upload refused")
	}
	big := make([]byte, 8<<20)
	code, header := uploadAs(t, caller{ip: homeA}, ts.URL, big)
	wantTooMany(t, code, header)
	if code, _ := uploadAs(t, caller{ip: homeB}, ts.URL, testPackBytes(t)); code != http.StatusOK {
		t.Errorf("another address: %d", code)
	}
	s.uploading.leave(addr)
	if code, _ := uploadAs(t, caller{ip: homeA}, ts.URL, testPackBytes(t)); code != http.StatusOK {
		t.Errorf("after the first upload ended: %d", code)
	}
	if n := len(s.uploading.visitors); n != 0 {
		t.Errorf("%d addresses remembered with no uploads", n)
	}
}

// TestUnpackTurns: one address never holds every place, and a request that
// gives up waiting holds none.
func TestUnpackTurns(t *testing.T) {
	t.Parallel()
	g := newGate(100, 4)
	greedy := g.enter(addrN(1))
	for range 3 {
		if _, err := greedy.unpackTurn(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := greedy.unpackTurn(ctx); err == nil {
		t.Fatal("one address got all the places")
	}
	other := g.enter(addrN(2))
	done, err := other.unpackTurn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// All four places are taken now.
	ctx, cancel = context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := other.unpackTurn(ctx); err == nil {
		t.Fatal("more places than configured")
	}
	done()
	if len(other.unpack) != 0 || len(g.unpack) != 3 {
		t.Errorf("places held: %d of the visitor, %d in all, want 0 and 3", len(other.unpack), len(g.unpack))
	}
}

func TestLimitsWithDefaults(t *testing.T) {
	t.Parallel()
	got := Limits{Rooms: 7}.withDefaults()
	want := DefaultLimits()
	want.Rooms = 7
	if got != want {
		t.Errorf("withDefaults = %+v, want %+v", got, want)
	}
}

func TestTooManyMessage(t *testing.T) {
	t.Parallel()
	for wait, want := range map[time.Duration][2]string{
		time.Millisecond:        {"1", `{"error":"Стоп. Попробуйте через 1 с"}`},
		9500 * time.Millisecond: {"10", `{"error":"Стоп. Попробуйте через 10 с"}`},
		90 * time.Second:        {"90", `{"error":"Стоп. Попробуйте через 2 мин"}`},
	} {
		w := httptest.NewRecorder()
		writeTooMany(w, wait, "Стоп")
		got := [2]string{w.Header().Get("Retry-After"), string(bytes.TrimSpace(w.Body.Bytes()))}
		if w.Code != http.StatusTooManyRequests || got != want {
			t.Errorf("%v: %d %q, want 429 %q", wait, w.Code, got, want)
		}
	}
}
