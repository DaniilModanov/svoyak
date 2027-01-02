package main

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"svoyak/internal/usecase/game"
)

const keyRequired = "keyRequired" // in the answer of GET /api/host

// These tests pin the command line people start the server with (SAN-59). They
// run the real program and never with its default folders or port.

// TestFlags builds the program once for all of them.
func TestFlags(t *testing.T) {
	t.Parallel()
	bin := buildServer(t)
	for name, test := range map[string]func(t *testing.T, bin string){
		"defaults": flagDefaults, "open server": flagsOfOpenServer, "folders": flagsOfFolders,
		"saves": savesFlag, "proxy": proxyFlags, "offline timeout": offlineTimeoutFlag,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, bin)
		})
	}
}

// flagDefaults reads the names and the defaults of all flags from -h.
func flagDefaults(t *testing.T, bin string) {
	t.Helper()
	home := t.TempDir()
	// The other flags are for the case that -h would not stop the program.
	cmd := exec.CommandContext(t.Context(), bin, //nolint:gosec // G204: программу только что собрал этот тест
		"-addr", "127.0.0.1:0", "-packs", home, "-uploads", home, "-saves", "", "-h")
	cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"))
	help, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("-h: %v\n%s", err, help)
	}
	profile := filepath.Join(home, ".config")
	if runtime.GOOS == "darwin" {
		profile = filepath.Join(home, "Library", "Application Support")
	}
	want := map[string]string{
		"addr string":              `":8080"`,
		"packs string":             `"game_examples"`,
		"web string":               "",
		"uploads string":           `"` + filepath.Join(profile, "svoyak", "uploads") + `"`,
		"saves string":             `"` + filepath.Join(profile, "svoyak", "saves") + `"`,
		"client-ip-header string":  "",
		"trusted-proxies string":   `"127.0.0.0/8,::1/128"`,
		"host-key-file string":     "",
		"instance string":          "",
		"offline-timeout duration": "5m0s",
	}
	got := map[string]string{}
	usage := regexp.MustCompile(`(?m)^ {2}-(.+)\n {4}\t.*?(?: \(default (.*)\))?$`)
	for _, flag := range usage.FindAllStringSubmatch(string(help), -1) {
		got[flag[1]] = flag[2]
	}
	if !maps.Equal(got, want) {
		t.Errorf("flags\n%v, want\n%v\n%s", got, want, help)
	}
}

// tryKey makes a request with this host key and returns its status.
func (p *process) tryKey(t *testing.T, path, key string) int {
	t.Helper()
	req := p.request(t, http.MethodGet, path, "", http.NoBody)
	req.Header.Set("X-Host-Key", key)
	resp, err := p.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp)
	return resp.StatusCode
}

func flagsOfOpenServer(t *testing.T, bin string) {
	t.Helper()
	const key = "example-host-key"
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ path, stdin string }{"stdin": {"-", key + "\n"}, "file": {keyFile, ""}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := startWith(t, bin, t.TempDir(), t.TempDir(), c.stdin, "-host-key-file", c.path, "-instance", "mark")
			var info map[string]any
			p.do(t, p.request(t, http.MethodGet, "/api/host", "", http.NoBody), &info)
			if !maps.Equal(info, map[string]any{keyRequired: true, "instance": "mark"}) {
				t.Errorf("GET /api/host: %v", info)
			}
			if right, wrong := p.tryKey(t, "/api/rooms", key), p.tryKey(t, "/api/rooms", "-"); right != http.StatusOK ||
				wrong != http.StatusUnauthorized {
				t.Errorf("the right key: %d, a wrong one: %d", right, wrong)
			}
		})
	}
}

func flagsOfFolders(t *testing.T, bin string) {
	t.Helper()
	page, packs := t.TempDir(), t.TempDir()
	for file, text := range map[string]string{
		filepath.Join(page, "index.html"): "my page", filepath.Join(packs, "mine.siq"): "not a pack, but listed",
	} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := startWith(t, bin, t.TempDir(), t.TempDir(), "", "-web", page, "-packs", packs)
	var info map[string]any
	p.do(t, p.request(t, http.MethodGet, "/api/host", "", http.NoBody), &info)
	if !maps.Equal(info, map[string]any{keyRequired: false}) {
		t.Errorf("GET /api/host: %v", info)
	}
	var list []struct{ File string }
	p.do(t, p.request(t, http.MethodGet, "/api/packs", "", http.NoBody), &list)
	if len(list) != 1 || list[0].File != "mine.siq" {
		t.Errorf("packs: %v", list)
	}
	resp, err := p.client.Do(p.request(t, http.MethodGet, "/", "", http.NoBody))
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp)
	if body, err := io.ReadAll(resp.Body); err != nil || string(body) != "my page" {
		t.Errorf("page: %q, %v", body, err)
	}
}

// savesFlag: a game is saved in the folder, and its pack stays in the
// other one. With an empty name there is nothing left of either.
func savesFlag(t *testing.T, bin string) {
	t.Helper()
	for _, on := range []bool{true, false} {
		folder, want := "", 0
		if on {
			folder, want = t.TempDir(), 1
		}
		p := startIn(t, bin, t.TempDir(), folder)
		p.room(t)
		if n := len(p.files(t)); n != 1 {
			t.Errorf("%d uploads while the game is on", n)
		}
		p.signal(t, syscall.SIGTERM)
		if code := p.exitCode(t); code != 0 {
			t.Errorf("exit code %d", code)
		}
		saves, err := filepath.Glob(filepath.Join(folder, "*.json"))
		if n := len(p.files(t)); err != nil || len(saves) != want || n != want {
			t.Errorf("saves on: %v; after the game %d uploads and saves %v, %v", on, n, saves, err)
		}
	}
}

// proxyFlags: who made a room, as its save tells, is taken from the header
// only if it is named and comes from a proxy that is trusted.
func proxyFlags(t *testing.T, bin string) {
	t.Helper()
	const header = "Cf-Connecting-Ip"
	for name, c := range map[string]struct {
		owner string
		flags []string
	}{
		"no header":     {"", nil},
		"this computer": {"198.51.100.1/32", []string{"-client-ip-header", header}},
		"another proxy": {
			"127.0.0.1/32", []string{"-client-ip-header", header, "-trusted-proxies", "192.0.2.1,192.0.2.128/25"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := startWith(t, bin, t.TempDir(), t.TempDir(), "", c.flags...)
			req := p.request(t, http.MethodPost, "/api/rooms", "",
				strings.NewReader(`{"userName":"Ведущий","role":"showman","packId":"`+p.upload(t)+`"}`))
			req.Header.Set(header, "198.51.100.1")
			p.do(t, req, &struct{}{})
			p.signal(t, syscall.SIGTERM)
			p.exitCode(t)
			files, err := filepath.Glob(filepath.Join(p.saves, "*.json"))
			if err != nil || len(files) != 1 {
				t.Fatalf("saves: %v, %v", files, err)
			}
			data, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			var save struct {
				Owner string `json:"owner"`
			}
			if err := json.Unmarshal(data, &save); err != nil || save.Owner != c.owner {
				t.Errorf("owner %q, %v, want %q", save.Owner, err, c.owner)
			}
		})
	}
}

// offlineTimeoutFlag: a place is kept for as long as the flag says.
func offlineTimeoutFlag(t *testing.T, bin string) {
	t.Helper()
	for _, c := range []struct {
		flags   []string
		seconds int64
	}{{nil, 300}, {[]string{"-offline-timeout", "90s"}, 90}} {
		p := startWith(t, bin, t.TempDir(), t.TempDir(), "", c.flags...)
		room, _ := p.room(t) // the showman has not opened the page yet
		var anna struct{ Token string }
		p.do(t, p.request(t, http.MethodPost, room+"/join", "", strings.NewReader(`{"userName":"Анна"}`)), &anna)
		state, _ := p.watch(t, room, anna.Token)
		var v game.View
		if err := json.Unmarshal([]byte(state), &v); err != nil {
			t.Fatal(err)
		}
		// The rest of the time may be what this slow computer has spent on requests.
		if left := v.Showman.FreesAt - v.ServerNow; left > c.seconds*1000 || left < (c.seconds-30)*1000 {
			t.Errorf("%v: the place is free in %d ms", c.flags, left)
		}
	}
}
