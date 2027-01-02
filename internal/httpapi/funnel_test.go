package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/usecase/game"
)

// funnelIPHeader is what README tells the owner to start the server with.
const funnelIPHeader = "X-Forwarded-For"

// newFunnel stands in for Tailscale Funnel as the visitor from address src
// sees it: TLS and HTTP/2 end here, and requests go on over plain HTTP from
// this computer. Headers are set as addProxyForwardedHeaders and
// addTailscaleIdentityHeaders do in ipn/ipnlocal/serve.go of Tailscale 1.98.2.
func newFunnel(t *testing.T, backend, src string) *httptest.Server {
	t.Helper()
	target, err := url.Parse(backend)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{}
	t.Cleanup(transport.CloseIdleConnections)
	ts := httptest.NewUnstartedServer(&httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = r.In.Host
			r.Out.Header.Set("X-Forwarded-Host", r.In.Host)
			r.Out.Header.Set("X-Forwarded-Proto", "https")
			r.Out.Header.Set(funnelIPHeader, src)
			r.Out.Header.Set("Tailscale-Funnel-Request", "?1")
		},
	})
	ts.EnableHTTP2 = true
	ts.StartTLS()
	t.Cleanup(ts.Close)
	return ts
}

// funnelPlayer is a visitor from the internet: a browser with its own cookies.
type funnelPlayer struct {
	client *http.Client
	base   string
	token  string
	room   string // path of the room
	forged string // X-Forwarded-For the player adds on their own
}

func newFunnelPlayer(t *testing.T, backend, src string) *funnelPlayer {
	t.Helper()
	ts := newFunnel(t, backend, src)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := ts.Client()
	client.Jar = jar
	return &funnelPlayer{client: client, base: ts.URL}
}

// funnelReply is a response whose body lives until the test ends.
type funnelReply struct {
	code   int
	header http.Header
	body   io.Reader
}

// do makes a request the way a browser does.
func (p *funnelPlayer) do(ctx context.Context, t *testing.T, method, path string, header http.Header, body io.Reader,
) funnelReply {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, p.base+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if header != nil {
		req.Header = header
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if p.forged != "" {
		req.Header.Set(funnelIPHeader, p.forged)
	}
	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeBody(t, resp) })
	if resp.ProtoMajor != 2 {
		t.Fatalf("%s %s over %s, want HTTP/2 as browsers use", method, path, resp.Proto)
	}
	return funnelReply{resp.StatusCode, resp.Header, resp.Body}
}

// call sends JSON and decodes the answer into out (if not nil).
func (p *funnelPlayer) call(t *testing.T, method, path string, body, out any) int {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	resp := p.do(t.Context(), t, method, path, nil, bytes.NewReader(data))
	if out != nil {
		if err := json.NewDecoder(resp.body).Decode(out); err != nil {
			t.Fatalf("%s %s: %d, %v", method, path, resp.code, err)
		}
	}
	return resp.code
}

// enter makes the player a member of the room they created or joined.
func (p *funnelPlayer) enter(t *testing.T, path string, req any) (roomID string) {
	t.Helper()
	var res joinResp
	if code := p.call(t, http.MethodPost, path, req, &res); code != http.StatusOK {
		t.Fatalf("POST %s: %d", path, code)
	}
	p.token, p.room = res.Token, "/api/rooms/"+res.RoomID
	return res.RoomID
}

func (p *funnelPlayer) act(t *testing.T, a entity.Action) {
	t.Helper()
	if code := p.call(t, http.MethodPost, p.room+"/action", a, nil); code != http.StatusOK {
		t.Fatalf("%s: %d", a.Type, code)
	}
}

// funnelStream is an open event stream.
type funnelStream struct {
	lines *bufio.Scanner
	leave func() // closes the page
}

// watch opens the event stream with nothing but the cookie jar, as EventSource
// does: a Secure cookie the browser would not send back shows up here.
func (p *funnelPlayer) watch(t *testing.T) *funnelStream {
	t.Helper()
	var info roomResp
	if code := p.call(t, http.MethodGet, p.room, nil, &info); code != http.StatusOK || info.ClientID == "" {
		t.Fatalf("room: %d %+v", code, info)
	}
	ctx, leave := context.WithCancel(t.Context())
	t.Cleanup(leave)
	browser := *p
	browser.token = ""
	resp := browser.do(ctx, t, http.MethodGet, p.room+"/events?client="+info.ClientID, nil, http.NoBody)
	if resp.code != http.StatusOK {
		t.Fatalf("event stream: %d", resp.code)
	}
	lines := bufio.NewScanner(resp.body)
	lines.Buffer(make([]byte, 1<<20), 1<<20)
	return &funnelStream{lines: lines, leave: leave}
}

// until reads views until one satisfies ok.
func (s *funnelStream) until(t *testing.T, what string, ok func(*game.View) bool) game.View {
	t.Helper()
	for s.lines.Scan() {
		data, isView := strings.CutPrefix(s.lines.Text(), "data: ")
		if !isView {
			continue
		}
		var view game.View
		if err := json.Unmarshal([]byte(data), &view); err != nil {
			t.Fatal(err)
		}
		if ok(&view) {
			return view
		}
	}
	t.Fatalf("the stream ended before: %s (%v)", what, s.lines.Err())
	return game.View{}
}

// stayQuiet reads heartbeats for d: they must come through the proxy one by one,
// not in a heap at the end.
func (s *funnelStream) stayQuiet(t *testing.T, d time.Duration) {
	t.Helper()
	pings := 0
	for start := time.Now(); time.Since(start) < d; {
		if !s.lines.Scan() {
			t.Fatalf("the quiet stream ended: %v", s.lines.Err())
		}
		if s.lines.Text() == ": ping" {
			pings++
		}
	}
	if pings < 3 {
		t.Errorf("%d heartbeats in %v", pings, d)
	}
}

// TestFunnelGame plays a question through the stand-in: joining, live events
// that outlast every global timeout, an answer, media, and the stop.
//
//nolint:paralleltest // проверяет таймауты в доли секунды, соседние тесты сбили бы замеры
func TestFunnelGame(t *testing.T) {
	cfg := entity.DefaultConfig()
	cfg.IntroTime = 50 * time.Millisecond
	sv := serve(t, &Options{ClientIPHeader: funnelIPHeader, Timeouts: tinyTimeouts(), Game: cfg})
	host, anna := newFunnelPlayer(t, sv.url, homeA), newFunnelPlayer(t, sv.url, homeB)
	var packs []PackInfo
	host.call(t, http.MethodGet, "/api/packs", nil, &packs)
	roomID := host.enter(t, "/api/rooms", createReq{UserName: showmanName, PackID: packs[0].ID, Role: entity.RoleShowman})
	anna.enter(t, "/api/rooms/"+roomID+"/join", joinReq{UserName: annaName, Role: entity.RolePlayer})

	hostSees, annaSees := host.watch(t), anna.watch(t)
	hostSees.until(t, "Анна в сети", func(v *game.View) bool { return v.Seats[0].Online })

	annaSees.stayQuiet(t, 5*tinyTimeouts().Write)
	host.act(t, entity.Action{Type: entity.ActionChat, Text: "Начинаем"})
	annaSees.until(t, "чат", func(v *game.View) bool { return v.Feed[len(v.Feed)-1].Text == "Начинаем" })

	host.act(t, entity.Action{Type: entity.ActionStart})
	hostSees.until(t, "табло", func(v *game.View) bool { return v.Phase == entity.PhaseChoose })
	host.act(t, entity.Action{Type: entity.ActionPick})
	view := annaSees.until(t, "вопрос", func(v *game.View) bool { return v.Phase == entity.PhaseQuestion })
	anna.wantPicturePart(t, view.Pack.Logo)
	for _, p := range []*funnelPlayer{host, anna} {
		p.act(t, entity.Action{Type: entity.ActionReady, Timer: view.TimerID})
	}
	annaSees.until(t, "отсчёт", func(v *game.View) bool { return v.Loading == nil })
	host.act(t, entity.Action{Type: entity.ActionOpenButtons})
	annaSees.until(t, "кнопка", func(v *game.View) bool { return v.Question != nil && v.Question.ButtonsOpen })
	anna.act(t, entity.Action{Type: entity.ActionBuzz})
	anna.act(t, entity.Action{Type: entity.ActionSay, Text: "Кот"})
	hostSees.until(t, "ответ", func(v *game.View) bool { return v.Question != nil && v.Question.Spoken == "Кот" })
	host.act(t, entity.Action{Type: entity.ActionJudge, Correct: true})
	annaSees.until(t, "очки", func(v *game.View) bool { return v.Seats[0].Score == 100 })

	annaSees.leave()
	hostSees.until(t, "Анна не в сети", func(v *game.View) bool { return !v.Seats[0].Online })

	sv.stop()
	stopped := false
	for hostSees.lines.Scan() {
		stopped = stopped || hostSees.lines.Text() == "event: stop"
	}
	if !stopped || hostSees.lines.Err() != nil {
		t.Errorf("stop event: %v, end of the stream: %v", stopped, hostSees.lines.Err())
	}
	if err := sv.wait(t, DefaultTimeouts().Shutdown); err != nil {
		t.Error(err)
	}
	if resp := anna.do(t.Context(), t, http.MethodGet, "/", nil, http.NoBody); resp.code != http.StatusBadGateway {
		t.Errorf("the tunnel without a server: %d", resp.code)
	}
}

// wantPicturePart asks for a part of the pack's picture.
func (p *funnelPlayer) wantPicturePart(t *testing.T, link string) {
	t.Helper()
	resp := p.do(t.Context(), t, http.MethodGet, link, http.Header{"Range": {"bytes=1-3"}}, http.NoBody)
	part, err := io.ReadAll(resp.body)
	whole := "/" + strconv.Itoa(len(testPNG))
	if err != nil || resp.code != http.StatusPartialContent || string(part) != "PNG" ||
		resp.header.Get("Content-Range") != "bytes 1-3"+whole {
		t.Errorf("range: %d %q %q %v", resp.code, resp.header.Get("Content-Range"), part, err)
	}
}

// TestFunnelLimits: players behind the tunnel have limits of their own, and
// nobody gets new ones by inventing an address.
func TestFunnelLimits(t *testing.T) {
	t.Parallel()
	const burst = 3
	s, ts := newTestServer(t, &Options{
		ClientIPHeader: funnelIPHeader,
		Limits:         Limits{Join: Rate{Burst: burst, Every: time.Hour}},
	})
	path := "/api/rooms/" + createRoom(t, ts.URL).RoomID + "/join"
	join := func(p *funnelPlayer) int {
		return p.call(t, http.MethodPost, path, joinReq{UserName: annaName, Role: entity.RolePlayer}, nil)
	}
	first, second := newFunnelPlayer(t, ts.URL, homeA), newFunnelPlayer(t, ts.URL, homeB)
	for i := range burst {
		first.forged = "203.0.113." + strconv.Itoa(i+1)
		if code := join(first); code != http.StatusOK {
			t.Fatalf("within the limit: %d", code)
		}
	}
	first.forged = "203.0.113.200"
	if code := join(first); code != http.StatusTooManyRequests {
		t.Errorf("over the limit with a forged address: %d", code)
	}
	if code := join(second); code != http.StatusOK {
		t.Errorf("another player: %d", code)
	}
	for _, home := range []string{homeA, homeB} {
		if _, ok := s.joins.buckets[netip.MustParsePrefix(home+"/32")]; !ok {
			t.Errorf("%s has no limit of its own", home)
		}
	}
	if n := len(s.joins.buckets); n != 2 {
		t.Errorf("%d addresses counted, want 2", n)
	}
}

// TestFunnelLargeUpload: a big pack passes through the proxy whole.
func TestFunnelLargeUpload(t *testing.T) {
	t.Parallel()
	const size = 48 << 20
	s, ts := newTestServer(t, &Options{ClientIPHeader: funnelIPHeader})
	noise := make([]byte, size)
	if _, err := rand.Read(noise); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "big.siq")
	writePack(t, file, packFile{storedVideo, 0, noise})
	pack, err := os.ReadFile(file) //nolint:gosec // G304: путь во временной папке самого теста
	if err != nil {
		t.Fatal(err)
	}

	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	part, err := mw.CreateFormFile("file", "big.siq")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(pack); err != nil {
		t.Fatal(err)
	}
	if err = mw.Close(); err != nil {
		t.Fatal(err)
	}
	header := http.Header{"Content-Type": {mw.FormDataContentType()}}
	resp := newFunnelPlayer(t, ts.URL, homeA).do(t.Context(), t, http.MethodPost, "/api/packs", header, &form)
	if resp.code != http.StatusOK {
		t.Fatalf("upload: %d", resp.code)
	}
	files := uploadFiles(t, s)
	if len(files) != 1 {
		t.Fatalf("files: %v", files)
	}
	got, err := os.ReadFile(files[0])
	if err != nil || !bytes.Equal(got, pack) {
		t.Errorf("%d bytes arrived of %d (%v)", len(got), len(pack), err)
	}
}
