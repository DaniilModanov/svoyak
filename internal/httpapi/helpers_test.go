package httpapi

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"svoyak/internal/usecase/game"
)

// testPackXML is a small valid package: one standard round with an image
// question and a final round.
const testPackXML = `<?xml version="1.0" encoding="utf-8"?>
<package name="Тестовый" version="5" logo="@pic.png"><rounds>
  <round name="Первый"><themes><theme name="Тема"><questions>
    <question price="100"><params><param name="question" type="content">
      <item>Что на картинке?</item><item type="image" isRef="True">pic.png</item>
    </param></params><right><answer>Кот</answer></right></question>
  </questions></theme></themes></round>
  <round name="Финал" type="final"><themes><theme name="Ф"><questions>
    <question price="0"><params><param name="question" type="content"><item>?</item></param></params>
    <right><answer>!</answer></right></question>
  </questions></theme></themes></round>
</rounds></package>`

// testPNG is served as Images/pic.png from the test pack.
const testPNG = "\x89PNG\r\n\x1a\nfake image bytes"

// packFile is one zip entry of a test pack.
type packFile struct {
	name   string
	method uint16
	data   []byte
}

// writeTestPack writes the test pack as dir/test.siq.
func writeTestPack(t *testing.T, dir string) {
	t.Helper()
	writePack(t, filepath.Join(dir, "test.siq"))
}

// writePack writes the test pack with more media files added.
func writePack(t *testing.T, file string, media ...packFile) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	// The default level takes seconds per big file under the race detector.
	zw.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(w, flate.BestSpeed)
	})
	files := append([]packFile{
		{"content.xml", zip.Deflate, []byte(testPackXML)},
		{"Images/pic.png", zip.Deflate, []byte(testPNG)},
	}, media...)
	for _, f := range files {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: f.name, Method: f.method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// newTestServer starts the real HTTP server (timeouts included) over a
// temporary packs folder holding the test pack. It notes the folders in opt.
func newTestServer(t *testing.T, opt *Options) (srv *Server, web *httptest.Server) {
	t.Helper()
	if opt.PacksDir == "" { // otherwise a restart with the folders of another server
		opt.PacksDir = t.TempDir()
		opt.UploadDir = t.TempDir()
		writeTestPack(t, opt.PacksDir)
	}
	if opt.Static == nil {
		opt.Static = fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}
	}
	if opt.Game == (game.Config{}) {
		opt.Game = game.DefaultConfig()
	}
	s, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(s)
	ts.Config = s.HTTPServer()
	ts.Start()
	t.Cleanup(ts.Close)
	return s, ts
}

// call sends a JSON request and decodes a JSON response into out (if not nil).
func call(t *testing.T, method, url string, body, out any) int {
	t.Helper()
	return callAs(t, caller{}, method, url, body, out)
}

// caller is who a test request comes from.
type caller struct {
	token string // room member
	ip    string // address reported by the tunnel (testIPHeader)
}

// testIPHeader is what servers in tests that use caller.ip are configured with.
const testIPHeader = "Cf-Connecting-Ip"

const (
	showmanName = "Ведущий"
	annaName    = "Анна"
	lockWord    = "тайна"
	packsPath   = "/api/packs"
	homeA       = "198.51.100.1"
	homeB       = "198.51.100.2"
)

// callAs is call on behalf of who.
func callAs(t *testing.T, who caller, method, url string, body, out any) int {
	t.Helper()
	code, _ := request(t, who, method, url, body, out)
	return code
}

// request is callAs that returns the headers too.
func request(t *testing.T, who caller, method, url string, body, out any) (code int, header http.Header) {
	t.Helper()
	var rd io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	return sendAs(t, who, method, url, "application/json", rd, out)
}

// send makes a request and decodes a JSON response into out (if not nil).
func send(t *testing.T, method, url, contentType string, body io.Reader, out any) int {
	t.Helper()
	code, _ := sendAs(t, caller{}, method, url, contentType, body, out)
	return code
}

func sendAs(t *testing.T, who caller, method, url, contentType string, body io.Reader, out any,
) (code int, header http.Header) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	if who.token != "" {
		req.Header.Set("Authorization", "Bearer "+who.token)
	}
	if who.ip != "" {
		req.Header.Set(testIPHeader, who.ip)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp)
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: decode: %v", method, url, err)
		}
	}
	return resp.StatusCode, resp.Header
}

// fetch makes a GET request and returns the status and headers.
func fetch(t *testing.T, url string) (code int, header http.Header) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp)
	return resp.StatusCode, resp.Header
}

func closeBody(t *testing.T, resp *http.Response) {
	t.Helper()
	if err := resp.Body.Close(); err != nil {
		t.Errorf("close body: %v", err)
	}
}

// createRoom creates a room on the test pack as its showman.
func createRoom(t *testing.T, base string) joinResp {
	t.Helper()
	return createRoomWith(t, base, "test.siq")
}

// createRoomWith creates a room playing the library pack with this file name.
func createRoomWith(t *testing.T, base, packFile string) joinResp {
	t.Helper()
	var packs []PackInfo
	call(t, http.MethodGet, base+"/api/packs", nil, &packs)
	packID := ""
	for _, p := range packs {
		if p.File == packFile {
			packID = p.ID
		}
	}
	if packID == "" {
		t.Fatalf("test pack not listed: %+v", packs)
	}
	var res joinResp
	req := createReq{UserName: showmanName, PackID: packID, Role: game.RoleShowman}
	code := call(t, http.MethodPost, base+"/api/rooms", req, &res)
	if code != http.StatusOK || res.Token == "" {
		t.Fatalf("create room: %d %+v", code, res)
	}
	return res
}
