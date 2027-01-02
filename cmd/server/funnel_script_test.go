package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The tests here run scripts/funnel-server.sh with stand-ins for tailscale, go
// and caffeinate. The real tailscale is never called: PATH holds only the
// stand-ins and the system folders, and TAILSCALE_APP is always set.

const (
	ownerKey    = "owner-key-from-file"
	scriptReady = "Сервер работает"
	scriptWait  = 20 * time.Second // the script starts dozens of programs
)

// funnelScript is one run of the script.
type funnelScript struct {
	stubs, home, notes string
	port               string
	env                []string

	cmd            *exec.Cmd
	stdout, stderr syncBuffer
}

// syncBuffer is written by the script while the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p) //nolint:wrapcheck // bytes.Buffer ошибок не возвращает
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newFunnelScript prepares a run on a free port. The stand-in for go "builds"
// the server by copying bin; with an empty bin the build fails.
func newFunnelScript(t *testing.T, bin string) *funnelScript {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("скрипт для sh")
	}
	s := &funnelScript{stubs: t.TempDir(), home: t.TempDir(), notes: t.TempDir(), port: freePort(t)}
	if bin == "" {
		s.stub(t, "go", `echo "ошибка сборки" >&2; exit 1`)
	} else {
		s.stub(t, "go", `[ "$1 $2 $4" = "build -o ./cmd/server" ] && cp "$REAL_SERVER" "$3"`)
	}
	s.stub(t, "caffeinate", `echo "$*" >"$NOTES/caffeinate"`)
	s.stub(t, "tailscale", tailscaleStub)
	s.env = []string{
		"PATH=" + s.stubs + ":/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + s.home, "TMPDIR=" + t.TempDir(),
		"NOTES=" + s.notes, "REAL_SERVER=" + bin,
		"TAILSCALE_APP=" + filepath.Join(s.stubs, "no-such-app"),
	}
	return s
}

// tailscaleStub notes how it was called and knows nothing but "funnel status".
const tailscaleStub = `echo "$*" >>"$NOTES/tailscale"
[ "$*" = "funnel status" ] || exit 1
echo "${FUNNEL_STATUS:-No serve config}"`

func (s *funnelScript) stub(t *testing.T, name, body string) {
	t.Helper()
	path := filepath.Join(s.stubs, name)
	script := []byte("#!/bin/sh\n" + body + "\n")
	if err := os.WriteFile(path, script, 0o700); err != nil { //nolint:gosec // G306: это программа
		t.Fatal(err)
	}
}

func (s *funnelScript) unstub(t *testing.T, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(s.stubs, name)); err != nil {
		t.Fatal(err)
	}
}

// note returns what a stand-in has written down.
func (s *funnelScript) note(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.notes, name)) //nolint:gosec // G304: папка самого теста
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func (s *funnelScript) output() string { return s.stdout.String() + s.stderr.String() }

func (s *funnelScript) start(t *testing.T) {
	t.Helper()
	// t.Context is canceled before the cleanup that stops the server.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), time.Minute)
	t.Cleanup(cancel)
	const script = "../../scripts/funnel-server.sh"
	s.cmd = exec.CommandContext(ctx, "sh", script, s.port) //nolint:gosec // G204: порт задаёт тест
	s.cmd.Env = s.env
	s.cmd.Stdout, s.cmd.Stderr = &s.stdout, &s.stderr
	s.cmd.WaitDelay = 5 * time.Second
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
}

// ready waits until the script has shown the command to open the access.
func (s *funnelScript) ready(t *testing.T) {
	t.Helper()
	s.start(t)
	t.Cleanup(func() { s.stop(t) })
	for deadline := time.Now().Add(scriptWait); !strings.Contains(s.stdout.String(), "Закрыть доступ"); {
		if time.Now().After(deadline) {
			t.Fatalf("the script is not ready:\n%s", s.output())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// stop ends the server as Ctrl+C does.
func (s *funnelScript) stop(t *testing.T) {
	t.Helper()
	if s.cmd.ProcessState != nil {
		return
	}
	if err := s.cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Error(err)
	}
	if err := s.cmd.Wait(); err != nil {
		t.Errorf("the server did not stop cleanly: %v\n%s", err, s.output())
	}
}

// refuses runs the script to its end and expects it to fail with this text
// and without the command to open the access.
func (s *funnelScript) refuses(t *testing.T, want string) {
	t.Helper()
	s.start(t)
	if err := s.cmd.Wait(); err == nil {
		t.Error("the script succeeded")
	}
	if out := s.output(); !strings.Contains(out, want) || strings.Contains(out, "tailscale funnel") {
		t.Errorf("want %q and no command to open the access, got:\n%s", want, out)
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, port := takePort(t)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func takePort(t *testing.T) (ln net.Listener, port string) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal(ln.Addr())
	}
	return ln, strconv.Itoa(addr.Port)
}

// checkKey asks the running server whether the key is right.
func (s *funnelScript) checkKey(t *testing.T, key string) int {
	t.Helper()
	link := "http://127.0.0.1:" + s.port + "/api/host"
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, link, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Host-Key", key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Error(err)
	}
	return resp.StatusCode
}

// TestFunnelScript is the whole way: the owner sees the key and the command,
// nobody else does, and Tailscale is only asked for its state.
func TestFunnelScript(t *testing.T) {
	t.Parallel()
	s := newFunnelScript(t, buildServer(t))
	s.ready(t)
	out := s.stdout.String()
	if !strings.Contains(out, "\n    tailscale funnel "+s.port+"\n") {
		t.Errorf("no command for port %s:\n%s", s.port, out)
	}
	found := regexp.MustCompile(`Ключ хозяина: ([a-z2-9]{5}(?:-[a-z2-9]{5}){3})\n`).FindStringSubmatch(out)
	if found == nil {
		t.Fatalf("no key:\n%s", out)
	}
	key := found[1]
	if code := s.checkKey(t, key); code != http.StatusOK {
		t.Errorf("shown key: %d", code)
	}
	if code := s.checkKey(t, key+"x"); code != http.StatusUnauthorized {
		t.Errorf("another key: %d", code)
	}
	if strings.Contains(s.stderr.String(), key) {
		t.Error("the key is in the log of the server")
	}
	// The script has become the server: its arguments and environment are what
	// others on this computer may see.
	pid := strconv.Itoa(s.cmd.Process.Pid)
	ps := exec.CommandContext(t.Context(), "ps", "eww", "-p", pid) //nolint:gosec // G204: номер своего процесса
	seen, err := ps.CombinedOutput()
	if err != nil {
		t.Fatalf("ps: %v\n%s", err, seen)
	}
	if args := string(seen); strings.Contains(args, key) || !strings.Contains(args, "-addr 127.0.0.1:"+s.port) ||
		!strings.Contains(args, "-client-ip-header X-Forwarded-For") {
		t.Errorf("process list: %s", args)
	}
	if got := s.note(t, "tailscale"); got != "funnel status" {
		t.Errorf("tailscale was called with %q", got)
	}
	// The script does not wait for caffeinate, so it may be a little late.
	for deadline := time.Now().Add(scriptWait); s.note(t, "caffeinate") == "" && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	if got := s.note(t, "caffeinate"); got != "-i -w "+pid {
		t.Errorf("caffeinate was called with %q, want the server %s", got, pid)
	}

	// The port is taken now, by a server that even answers /api/host.
	second := newFunnelScript(t, "")
	second.port = s.port
	second.refuses(t, "уже занят")
}

func TestFunnelScriptOwnKey(t *testing.T) {
	t.Parallel()
	s := newFunnelScript(t, buildServer(t))
	s.unstub(t, "tailscale")
	s.stub(t, "app", tailscaleStub)
	app := filepath.Join(s.stubs, "app")
	keyFile := filepath.Join(s.home, "my key")
	if err := os.WriteFile(keyFile, []byte(ownerKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.env = append(s.env, "KEY_FILE="+keyFile, "TAILSCALE_APP="+app, "FUNNEL_STATUS=# Funnel on:")
	s.ready(t)
	if code := s.checkKey(t, ownerKey); code != http.StatusOK {
		t.Errorf("the owner's key: %d", code)
	}
	if out := s.output(); strings.Contains(out, ownerKey) || !strings.Contains(out, keyFile) {
		t.Errorf("want the name of the file and not the key in it:\n%s", out)
	}
	if out := s.output(); !strings.Contains(out, app+" funnel "+s.port) {
		t.Errorf("the command does not use the program inside the app:\n%s", out)
	}
	if !strings.Contains(s.stderr.String(), "Funnel уже открыт") {
		t.Error("no warning that the access is open already")
	}
}

func TestFunnelScriptWithoutTailscale(t *testing.T) {
	t.Parallel()
	s := newFunnelScript(t, buildServer(t))
	s.unstub(t, "tailscale")
	if runtime.GOOS != "darwin" { // macOS has the real one in /usr/bin
		s.unstub(t, "caffeinate")
	}
	s.ready(t)
	if !strings.Contains(s.stderr.String(), "Tailscale не найден") {
		t.Errorf("no word about the missing program:\n%s", s.output())
	}
}

func TestFunnelScriptRefuses(t *testing.T) {
	t.Parallel()
	for _, port := range []string{"0", "080", "65536", "123456", "80a", "-1", "80 81", "$(id)"} {
		s := newFunnelScript(t, "")
		s.port = port
		s.refuses(t, "Неверный порт «"+port+"»")
		if got := s.note(t, "tailscale"); got != "" {
			t.Errorf("port %q: tailscale was called with %q", port, got)
		}
	}

	t.Run("port taken by a silent program", func(t *testing.T) {
		t.Parallel()
		s := newFunnelScript(t, "")
		ln, port := takePort(t)
		defer func() {
			if err := ln.Close(); err != nil {
				t.Error(err)
			}
		}()
		s.port = port
		s.refuses(t, "уже занят")
	})
	t.Run("key file", func(t *testing.T) {
		t.Parallel()
		empty := filepath.Join(t.TempDir(), "empty")
		if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]string{empty: "нет ключа", empty + "-none": "Не читается"} {
			s := newFunnelScript(t, "")
			s.env = append(s.env, "KEY_FILE="+path)
			s.refuses(t, want)
		}
	})
	t.Run("build fails", func(t *testing.T) {
		t.Parallel()
		newFunnelScript(t, "").refuses(t, "ошибка сборки")
	})
	t.Run("server does not start", func(t *testing.T) {
		t.Parallel()
		s := newFunnelScript(t, "/usr/bin/false")
		s.refuses(t, "Сервер не запустился")
	})
}

// TestFunnelScriptChecksWhoAnswers: something else that answers on the port
// after the check is not taken for the server.
func TestFunnelScriptChecksWhoAnswers(t *testing.T) {
	t.Parallel()
	s := newFunnelScript(t, "")
	s.stub(t, "go", `printf '#!/bin/sh\nexec sleep 3\n' >"$3" && chmod +x "$3" && : >"$NOTES/built"`)
	s.start(t)
	for deadline := time.Now().Add(scriptWait); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(s.notes, "built")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not built:\n%s", s.output())
		}
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:"+s.port)
	if err != nil {
		t.Fatal(err)
	}
	asked := make(chan struct{}, 1000)
	other := &http.Server{
		ReadHeaderTimeout: time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			asked <- struct{}{}
			if err := json.NewEncoder(w).Encode(map[string]any{"keyRequired": true, "instance": "other"}); err != nil {
				t.Error(err)
			}
		}),
	}
	go func() { _ = other.Serve(ln) }()  //nolint:errcheck // закрывается в конце теста
	defer func() { _ = other.Close() }() //nolint:errcheck // тест уже закончен
	if err := s.cmd.Wait(); err != nil {
		t.Errorf("stand-in server: %v", err)
	}
	if len(asked) == 0 {
		t.Error("the script has not asked who is there")
	}
	if out := s.output(); strings.Contains(out, scriptReady) || !strings.Contains(out, "Сервер не запустился") {
		t.Errorf("another program was taken for the server:\n%s", out)
	}
}
