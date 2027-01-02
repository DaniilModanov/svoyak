// Package httpapi_test pins what the server promises to pages and files made
// before an update (SAN-59). It uses nothing but HTTP, the folders of the
// server and its options, so moving code between packages changes only imports.
//
// The real HTTP server runs over connections in memory, in a synctest bubble:
// clocks, and with them Retry-After and the time a game has left, are exact.
package httpapi_test

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"

	"svoyak/internal/httpapi"
	"svoyak/internal/usecase/game"
)

// pinnedPack is played by the saved games in testdata/saves. They know it by
// its checksum and the name of its file: any change here makes them useless.
const pinnedPack = `<?xml version="1.0" encoding="utf-8"?>
<package name="Образец" version="5"><rounds>
  <round name="Первый"><themes><theme name="Разное"><questions>
    <question price="100"><params><param name="question" type="content"><item>Простой вопрос</item></param></params>
      <right><answer>Ответ</answer></right></question>
    <question price="200"><params><param name="question" type="content">
      <item type="image" isRef="True">pic.png</item></param></params>
      <right><answer>Картинка</answer></right></question>
    <question price="300" type="secret"><params>
      <param name="price" type="numberSet"><numberSet minimum="100" maximum="500" step="200"/></param>
      <param name="question" type="content"><item>Кот в мешке</item></param></params>
      <right><answer>Кот</answer></right></question>
    <question price="400" type="stake"><params><param name="question" type="content">
      <item>Аукцион</item></param></params>
      <right><answer>Ставка</answer></right></question>
    <question price="500" type="forAll"><params><param name="question" type="content">
      <item>Для всех</item></param></params>
      <right><answer>Все</answer></right></question>
    <question price="600" type="noRisk"><params><param name="question" type="content">
      <item>Без риска</item></param></params>
      <right><answer>Даром</answer></right></question>
  </questions></theme></themes></round>
  <round name="Финал" type="final"><themes>
    <theme name="Раз"><questions><question price="0"><params><param name="question" type="content">
      <item>Финал 1</item></param></params><right><answer>1</answer></right></question></questions></theme>
    <theme name="Два"><questions><question price="0"><params><param name="question" type="content">
      <item>Финал 2</item></param></params><right><answer>2</answer></right></question></questions></theme>
    <theme name="Три"><questions><question price="0"><params><param name="question" type="content">
      <item>Финал 3</item></param></params><right><answer>3</answer></right></question></questions></theme>
  </themes></round>
</rounds></package>`

const (
	contentFile  = "content.xml"
	pictureFile  = "Images/pic.png"
	packFileName = "pinned.siq"
	packID       = "f-926511d594" // made of packFileName
	bigFile      = "Video/long.mp4"
	bigFileSize  = 1 << 20 // does not fit in the buffers of a connection
	roomPassword = "example-password"

	ipHeader = "X-Test-Ip"
	homeIP   = "198.51.100.1" // reserved for documentation, as RFC 5737 says

	apiRooms = "/api/rooms"
	apiPacks = "/api/packs"
)

// People of the room every game here is played in, by their names.
const (
	host  = "Ведущий"
	anna  = "Анна"  // seat 0
	boris = "Борис" // seat 1
	clara = "Клара" // seat 2
	vera  = "Вера"  // a viewer
)

// Actions that are in several games. $timer is the timer the member sees.
const (
	claraRich    = `{"type":"setScore","seat":2,"amount":2000}`
	bid400       = `{"type":"bid","kind":"raise","amount":400}`
	pickForAll   = `{"type":"pick","question":4}`
	doReady      = `{"type":"ready","timer":$timer}`
	nextRound    = `{"type":"nextRound"}`
	doStart      = `{"type":"start"}`
	doNext       = `{"type":"next"}`
	pickSimple   = `{"type":"pick"}`
	pickPicture  = `{"type":"pick","question":1}`
	openButtons  = `{"type":"openButtons"}`
	doBuzz       = `{"type":"buzz"}`
	judgeWrong   = `{"type":"judge"}`
	judgeRight   = `{"type":"judge","correct":true}`
	removeFirst  = `{"type":"removeTheme"}`
	removeSecond = `{"type":"removeTheme","theme":1}`
	addTime      = `{"type":"addTime","timer":$timer}`
	doBegin      = `{"type":"begin","timer":$timer}`
	doPause      = `{"type":"pause"}`
	sayAnswer    = `{"type":"say","text":"Ответ"}`
	standUp      = `{"type":"seat","role":"viewer"}`
	borisRich    = `{"type":"setScore","seat":1,"amount":1000}`
	doFold       = `{"type":"bid","kind":"pass"}`
	bidAllIn     = `{"type":"bid","kind":"allin"}`
	freeClara    = `{"type":"freeSeat","seat":2,"name":"` + clara + `","online":true}`
)

// Phases as they are in the protocol and in the saves.
const (
	inLobby    = "lobby"
	inChoose   = "choose"
	inSecret   = "secretPrice"
	inAuction  = "auction"
	inQuestion = "question"
	inWritten  = "written"
	inJudging  = "writtenJudge"
	inAnswer   = "answer"
)

func everybody() []string { return []string{host, anna, boris, clara, vera} }

// zipOf packs files into a .siq.
func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range []string{contentFile, pictureFile, bigFile} {
		data, ok := files[name]
		if !ok {
			continue
		}
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// memory is a listener and a dialer of connections in memory. Unlike sockets,
// they let the clock of a bubble go on.
type memory struct {
	conns  chan net.Conn
	closed chan struct{}
	stop   func()
}

func newMemory() *memory {
	closed := make(chan struct{})
	return &memory{conns: make(chan net.Conn), closed: closed, stop: sync.OnceFunc(func() { close(closed) })}
}

func (m *memory) Accept() (net.Conn, error) {
	select {
	case c := <-m.conns:
		return c, nil
	case <-m.closed:
		return nil, net.ErrClosed
	}
}

func (m *memory) Close() error {
	m.stop()
	return nil
}

func (*memory) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1} }

func (m *memory) dial(context.Context, string, string) (net.Conn, error) {
	client, srv := net.Pipe()
	select {
	case m.conns <- local{srv}:
		return client, nil
	case <-m.closed:
		return nil, net.ErrClosed
	}
}

// local is a connection that seems to come from a tunnel on this computer.
type local struct{ net.Conn }

func (local) RemoteAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2} }

// bench is a running server with one room.
type bench struct {
	t      *testing.T
	srv    *httpapi.Server
	opt    *httpapi.Options
	client *http.Client
	stop   func()
	room   string // its address
	people map[string]*person
}

type person struct {
	id, token string
	cookie    string
	leave     func()                 // closes the page
	state     atomic.Pointer[string] // the last one the page got
}

// newBench starts a server. Folders that opt does not name are temporary, and
// pinnedPack is the only one in the library.
func newBench(t *testing.T, opt *httpapi.Options) *bench {
	t.Helper()
	if opt.PacksDir == "" {
		opt.PacksDir = t.TempDir()
		writeFile(t, filepath.Join(opt.PacksDir, packFileName), zipOf(t, map[string]string{
			contentFile: pinnedPack, pictureFile: "picture", bigFile: strings.Repeat("v", bigFileSize),
		}))
	}
	if opt.UploadDir == "" {
		opt.UploadDir = t.TempDir()
	}
	opt.Static = fstest.MapFS{"index.html": {Data: []byte("the page")}}
	opt.Game = game.DefaultConfig()
	opt.ClientIPHeader = ipHeader
	srv, err := httpapi.New(opt)
	if err != nil {
		t.Fatal(err)
	}
	wire := newMemory()
	transport := &http.Transport{DialContext: wire.dial, DisableCompression: true}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		if err := srv.Serve(ctx, wire); err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	b := &bench{t: t, srv: srv, opt: opt, client: &http.Client{Transport: transport}, people: map[string]*person{}}
	b.stop = func() {
		cancel()
		<-ended
		transport.CloseIdleConnections()
	}
	t.Cleanup(b.stop)
	return b
}

// answer is a whole response.
type answer struct {
	status int
	header http.Header
	body   string
}

// request prepares a request from homeIP. headers are names and values.
func (b *bench) request(method, path, body string, headers ...string) *http.Request {
	b.t.Helper()
	req, err := http.NewRequestWithContext(b.t.Context(), method, "http://svoyak"+path, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	req.Header.Set(ipHeader, homeIP)
	for pair := range slices.Chunk(headers, 2) {
		req.Header.Set(pair[0], pair[1])
	}
	return req
}

func (b *bench) send(req *http.Request) answer {
	b.t.Helper()
	resp, err := b.client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		b.t.Fatal(err)
	}
	b.close(resp)
	if resp.Close { // the client takes this header away
		resp.Header.Set("Connection", "close")
	}
	return answer{resp.StatusCode, resp.Header, string(body)}
}

func (b *bench) close(resp *http.Response) {
	b.t.Helper()
	if err := resp.Body.Close(); err != nil {
		b.t.Error(err)
	}
}

func (b *bench) call(method, path, body string, headers ...string) answer {
	b.t.Helper()
	return b.send(b.request(method, path, body, headers...))
}

// decode reads the answer to a request that must succeed.
func (b *bench) decode(a answer, out any) {
	b.t.Helper()
	if a.status != http.StatusOK {
		b.t.Fatalf("status %d: %s", a.status, a.body)
	}
	if err := json.Unmarshal([]byte(a.body), out); err != nil {
		b.t.Fatal(err)
	}
}

// open creates the room, which has a password and three seats.
func (b *bench) open() {
	b.t.Helper()
	var made struct{ RoomID, Token string }
	b.decode(b.call(http.MethodPost, apiRooms, `{"userName":"`+host+`","roomName":"Образец","password":"`+roomPassword+
		`","packId":"`+packID+`","maxPlayers":3,"role":"showman"}`), &made)
	b.room = apiRooms + "/" + made.RoomID
	b.people[host] = &person{token: made.Token}
}

// gather opens the room, seats everybody and opens their pages.
func (b *bench) gather() {
	b.t.Helper()
	b.open()
	b.enter(host)
	for _, name := range []string{anna, boris, clara, vera} {
		role := "player"
		if name == vera {
			role = "viewer"
		}
		var joined struct{ Token string }
		b.decode(b.call(http.MethodPost, b.room+"/join",
			`{"userName":"`+name+`","password":"`+roomPassword+`","role":"`+role+`"}`), &joined)
		b.people[name] = &person{token: joined.Token}
		b.enter(name)
	}
}

// enter opens the page of a member, which then gets every new state.
func (b *bench) enter(name string) {
	b.t.Helper()
	p := b.people[name]
	b.meet(name)
	ctx, leave := context.WithCancel(b.t.Context())
	req := b.request(http.MethodGet, b.room+"/events?client="+p.id, "", "Cookie", p.cookie).WithContext(ctx)
	resp, err := b.client.Do(req) //nolint:bodyclose // закрывает горутина ниже, когда страницу покидают
	if err != nil {
		leave()
		b.t.Fatal(err)
	}
	ended := make(chan struct{})
	p.leave = func() {
		leave()
		<-ended
		synctest.Wait()
	}
	go func() {
		defer close(ended)
		defer resp.Body.Close() //nolint:errcheck // страницу закрыли посреди ответа, ошибка тут ожидаема
		for r := bufio.NewReader(resp.Body); ; {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if state, ok := strings.CutPrefix(line, "data: "); ok {
				p.state.Store(&state)
			}
		}
	}()
	synctest.Wait()
}

// meet finds out how the member opens the event stream.
func (b *bench) meet(name string) {
	b.t.Helper()
	p := b.people[name]
	a := b.call(http.MethodGet, b.room, "", "Authorization", "Bearer "+p.token)
	var info struct{ ClientID string }
	b.decode(a, &info)
	p.id = info.ClientID
	p.cookie, _, _ = strings.Cut(a.header.Get("Set-Cookie"), ";")
}

// view is the part of the state the tests look at.
type view struct {
	Phase       string  `json:"phase"`
	TimerID     int     `json:"timerId"`
	ShowmanVote item    `json:"showmanVote"`
	Question    content `json:"question"`
}

type content struct {
	Content []item `json:"content"`
}

type item struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

func (b *bench) view(name string) view {
	b.t.Helper()
	var v view
	if state := b.people[name].state.Load(); state != nil {
		if err := json.Unmarshal([]byte(*state), &v); err != nil {
			b.t.Fatal(err)
		}
	}
	return v
}

// move is an action of somebody in the room.
type move struct{ who, action string }

// act sends an action, with $timer and $vote as the page of this member has
// them, and waits until everybody knows what came of it.
func (b *bench) act(m move) answer {
	b.t.Helper()
	v := b.view(m.who)
	body := strings.NewReplacer("$timer", strconv.Itoa(v.TimerID), "$vote", v.ShowmanVote.ID).Replace(m.action)
	a := b.call(http.MethodPost, b.room+"/action", body, "Authorization", "Bearer "+b.people[m.who].token)
	synctest.Wait()
	return a
}

func (b *bench) play(moves ...move) {
	b.t.Helper()
	for _, m := range moves {
		if a := b.act(m); a.status != http.StatusOK {
			b.t.Fatalf("%s %s: %d %s", m.who, m.action, a.status, a.body)
		}
	}
}

// flat is a header without what depends on the moment and the length.
func flat(h http.Header) map[string]string {
	out := map[string]string{}
	for name, values := range h {
		out[name] = strings.Join(values, ", ")
	}
	maps.DeleteFunc(out, func(name, _ string) bool { return name == "Date" || name == "Content-Length" })
	return out
}

// TestStreamHeaders: Cache-Control and X-Accel-Buffering keep proxies between
// the server and the page from holding events back.
func TestStreamHeaders(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, &httpapi.Options{})
		b.open()
		b.meet(host)
		p := b.people[host]
		resp, err := b.client.Do(b.request(http.MethodGet, b.room+"/events?client="+p.id, "", "Cookie", p.cookie))
		if err != nil {
			t.Fatal(err)
		}
		defer b.close(resp)
		// The rest of the headers are on every answer, a refusal or not.
		want := refuse(http.StatusOK, "",
			contentType, "text/event-stream", "Cache-Control", "no-cache", "X-Accel-Buffering", "no").header
		if got := flat(resp.Header); resp.StatusCode != http.StatusOK || !maps.Equal(got, want) {
			t.Errorf("status %d, headers\n%v, want 200 and\n%v", resp.StatusCode, got, want)
		}
	})
}
