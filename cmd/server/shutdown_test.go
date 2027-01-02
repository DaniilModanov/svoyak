package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testPackXML = `<?xml version="1.0" encoding="utf-8"?>
<package name="Тестовый" version="5"><rounds><round name="Первый"><themes><theme name="Тема"><questions>
  <question price="100"><params><param name="question" type="content"><item>?</item></param></params>
  <right><answer>!</answer></right></question>
</questions></theme></themes></round></rounds></package>`

// patience is how long a test waits for what should happen at once. It is
// less than the server waits for running requests.
const patience = 5 * time.Second

// buildServer builds the real binary, with the race detector if the test has
// it: a race then changes the exit code.
func buildServer(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("на Windows нельзя послать сигнал другому процессу")
	}
	bin := filepath.Join(t.TempDir(), "server")
	args := []string{"build", "-o", bin}
	if info, ok := debug.ReadBuildInfo(); ok &&
		slices.Contains(info.Settings, debug.BuildSetting{Key: "-race", Value: "true"}) {
		args = append(args, "-race")
	}
	cmd := exec.CommandContext(t.Context(), "go", append(args, ".")...) //nolint:gosec // G204: аргументы заданы здесь же
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// process is a running server.
type process struct {
	cmd     *exec.Cmd
	url     string
	uploads string
	saves   string
	log     chan string // lines of its log; closed when it ends
	client  *http.Client
}

func start(t *testing.T, bin string) *process {
	t.Helper()
	return startIn(t, bin, t.TempDir(), t.TempDir())
}

// startIn starts the server with the folders of another one, as after a restart.
func startIn(t *testing.T, bin, uploads, saves string) *process {
	t.Helper()
	return startWith(t, bin, uploads, saves, "")
}

// startWith starts the server with more flags and with a text on its stdin.
func startWith(t *testing.T, bin, uploads, saves, stdin string, more ...string) *process {
	t.Helper()
	p := &process{
		uploads: uploads, saves: saves, log: make(chan string, 100),
		client: &http.Client{Transport: &http.Transport{ExpectContinueTimeout: time.Minute}},
	}
	args := append([]string{
		"-addr", "127.0.0.1:0", "-packs", t.TempDir(), "-uploads", p.uploads, "-saves", p.saves,
	}, more...)
	//nolint:gosec // G204: программу только что собрал этот тест
	p.cmd = exec.CommandContext(t.Context(), bin, args...)
	p.cmd.Stdin = strings.NewReader(stdin)
	stderr, err := p.cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(p.log)
		for sc := bufio.NewScanner(stderr); sc.Scan(); {
			p.log <- sc.Text()
		}
	}()
	line := p.waitLog(t, "Свояк запущен: ")
	_, address, _ := strings.Cut(line, "запущен: ")
	p.url, _, _ = strings.Cut(address, " ")
	return p
}

// waitLog waits for a line of the log with text in it.
func (p *process) waitLog(t *testing.T, text string) string {
	t.Helper()
	timeout := time.After(patience)
	for {
		select {
		case line, ok := <-p.log:
			if !ok {
				t.Fatalf("the server ended without %q in the log", text)
			}
			t.Log(line)
			if strings.Contains(line, text) {
				return line
			}
		case <-timeout:
			t.Fatalf("no %q in the log", text)
		}
	}
}

func (p *process) signal(t *testing.T, sig os.Signal) {
	t.Helper()
	if err := p.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
}

// exitCode waits for the process to end. It is -1 if a signal ended it.
func (p *process) exitCode(t *testing.T) int {
	t.Helper()
	timeout := time.After(patience)
	for {
		select {
		case line, ok := <-p.log:
			if ok {
				t.Log(line)
				continue
			}
			if err := p.cmd.Wait(); err != nil {
				t.Logf("exit: %v", err)
			}
			return p.cmd.ProcessState.ExitCode()
		case <-timeout:
			t.Fatal("the server has not ended")
		}
	}
}

// request prepares a request on behalf of a room member.
func (p *process) request(t *testing.T, method, path, token string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, p.url+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

// do makes a request that must succeed, decodes the answer into out and
// returns the cookies set.
func (p *process) do(t *testing.T, req *http.Request, out any) []*http.Cookie {
	t.Helper()
	resp, err := p.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s: %d", req.Method, req.URL.Path, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatal(err)
	}
	return resp.Cookies()
}

func closeBody(t *testing.T, resp *http.Response) {
	t.Helper()
	if err := resp.Body.Close(); err != nil {
		t.Errorf("close body: %v", err)
	}
}

// upload sends the test pack and returns its ID.
func (p *process) upload(t *testing.T) string {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "test.siq")
	if err != nil {
		t.Fatal(err)
	}
	pack := zip.NewWriter(part)
	content, err := pack.Create("content.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(content, testPackXML); err != nil {
		t.Fatal(err)
	}
	if err := pack.Close(); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := p.request(t, http.MethodPost, "/api/packs", "", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	var info struct{ ID string }
	p.do(t, req, &info)
	return info.ID
}

// room creates a room on an uploaded pack.
func (p *process) room(t *testing.T) (path, token string) {
	t.Helper()
	body := `{"userName":"Ведущий","role":"showman","packId":"` + p.upload(t) + `"}`
	var room struct{ RoomID, Token string }
	p.do(t, p.request(t, http.MethodPost, "/api/rooms", "", strings.NewReader(body)), &room)
	return "/api/rooms/" + room.RoomID, room.Token
}

// events opens the event stream and skips the first event.
func (p *process) events(t *testing.T, room, token string) *bufio.Reader {
	t.Helper()
	_, events := p.watch(t, room, token)
	return events
}

// watch opens the event stream and returns the state from the first event.
func (p *process) watch(t *testing.T, room, token string) (state string, events *bufio.Reader) {
	t.Helper()
	var info struct{ ClientID string }
	cookies := p.do(t, p.request(t, http.MethodGet, room, token, http.NoBody), &info)
	req := p.request(t, http.MethodGet, room+"/events?client="+info.ClientID, "", http.NoBody)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	stream, err := p.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeBody(t, stream) })
	events = bufio.NewReader(stream.Body)
	line, err := events.ReadString('\n')
	state, ok := strings.CutPrefix(line, "data: ")
	if err != nil || !ok {
		t.Fatalf("first event: %.20q, %v", line, err)
	}
	return state, events
}

// slowChat starts sending a chat message. When it returns, the server is
// already reading the message; finish sends the rest and returns the status,
// 0 if there was no answer.
func (p *process) slowChat(t *testing.T, room, token string) (finish func() int) {
	t.Helper()
	pr, pw := io.Pipe()
	req := p.request(t, http.MethodPost, room+"/action", token, pr)
	req.Header.Set("Expect", "100-continue") // the answer comes when the handler reads the body
	reading := make(chan struct{})
	trace := &httptrace.ClientTrace{Got100Continue: func() { close(reading) }}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	status := make(chan int, 1)
	go func() {
		resp, err := p.client.Do(req)
		if err != nil {
			status <- 0
			return
		}
		closeBody(t, resp)
		status <- resp.StatusCode
	}()
	select {
	case <-reading:
	case <-time.After(patience):
		t.Fatal("the slow request has not started")
	}
	return func() int {
		_, err := io.WriteString(pw, `{"type":"chat","text":"привет"}`)
		if err != nil {
			t.Errorf("slow request: %v", err)
		}
		if err := pw.Close(); err != nil {
			t.Errorf("slow request: %v", err)
		}
		return <-status
	}
}

func (p *process) wantNoConnections(t *testing.T) {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", strings.TrimPrefix(p.url, "http://"))
	if err != nil {
		return
	}
	t.Error("a new connection was accepted")
	if err := conn.Close(); err != nil {
		t.Error(err)
	}
}

func (p *process) files(t *testing.T) []os.DirEntry {
	t.Helper()
	files, err := os.ReadDir(p.uploads)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestSignalStopsServer(t *testing.T) {
	t.Parallel()
	bin := buildServer(t)
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			p := start(t, bin)
			unclaimed := p.upload(t) // no room takes it
			room, token := p.room(t)
			events := p.events(t, room, token)
			finish := p.slowChat(t, room, token)
			if n := len(p.files(t)); n != 2 {
				t.Fatalf("%d uploads, want 2", n)
			}

			p.signal(t, sig)
			rest, err := io.ReadAll(events) // an error here would be a broken stream
			if err != nil || !strings.HasSuffix(string(rest), "event: stop\ndata: {}\n\n") {
				t.Errorf("the stream ended with %q, %v", rest, err)
			}
			// The slow request is still running, but nobody else gets in.
			p.wantNoConnections(t)
			if code := finish(); code != http.StatusOK {
				t.Errorf("running request: %d", code)
			}
			if code := p.exitCode(t); code != 0 {
				t.Errorf("exit code %d, want 0", code)
			}
			if left := p.files(t); len(left) != 1 || left[0].Name() == unclaimed+".siq" {
				t.Errorf("uploads left: %v, want only the pack of the saved room", left)
			}
		})
	}
}

func TestSecondSignalStopsAtOnce(t *testing.T) {
	t.Parallel()
	p := start(t, buildServer(t))
	room, token := p.room(t)
	p.slowChat(t, room, token) // never finished: the server would wait for it
	p.signal(t, syscall.SIGTERM)
	p.waitLog(t, "останавливаемся")
	p.signal(t, syscall.SIGTERM)
	if code := p.exitCode(t); code != -1 {
		t.Errorf("exit code %d, want none: ended by the signal", code)
	}
}

func TestRunReportsStartFailure(t *testing.T) {
	t.Parallel()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // the subtests go on after this function returns
		if err := ln.Close(); err != nil {
			t.Error(err)
		}
	})
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, breakIt := range map[string]func(f *flags){
		"address in use":        func(f *flags) { f.addr = ln.Addr().String() },
		"uploads is a file":     func(f *flags) { f.uploads = file },
		"proxy is a name":       func(f *flags) { f.proxies = "localhost" },
		"saves are public":      func(f *flags) { f.saves = filepath.Join(f.webDir, "saves") },
		"offline timeout short": func(f *flags) { f.offlineTimeout = time.Second },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := flags{
				addr: "127.0.0.1:0", packs: t.TempDir(), uploads: t.TempDir(), saves: t.TempDir(), webDir: t.TempDir(),
				offlineTimeout: time.Minute,
			}
			breakIt(&f)
			if err := run(f); err == nil {
				t.Error("no error")
			}
		})
	}
}

func TestStartFailureExitCode(t *testing.T) {
	t.Parallel()
	bin := buildServer(t)
	busy := strings.TrimPrefix(start(t, bin).url, "http://")
	for name, args := range map[string][]string{
		"address in use": {"-addr", busy},
		"bad flag":       {"-offline-timeout", "1s"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			args = append(args, "-packs", t.TempDir(), "-uploads", t.TempDir(), "-saves", t.TempDir())
			cmd := exec.CommandContext(t.Context(), bin, args...) //nolint:gosec // G204: программу только что собрал этот тест
			out, err := cmd.CombinedOutput()
			if code := cmd.ProcessState.ExitCode(); err == nil || code != 1 {
				t.Errorf("exit code %d, want 1; log:\n%s", code, out)
			}
		})
	}
}
