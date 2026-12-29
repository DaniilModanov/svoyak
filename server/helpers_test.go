package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"svoyak/game"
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
var testPNG = []byte("\x89PNG\r\n\x1a\nfake image bytes")

// writeTestPack writes the test pack as dir/test.siq.
func writeTestPack(t *testing.T, dir string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range map[string][]byte{"content.xml": []byte(testPackXML), "Images/pic.png": testPNG} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test.siq"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newTestServer starts the real HTTP server (timeouts included) over a
// temporary packs folder holding the test pack.
func newTestServer(t *testing.T, opt Options) (*Server, *httptest.Server) {
	t.Helper()
	packs := t.TempDir()
	writeTestPack(t, packs)
	opt.PacksDir = packs
	opt.UploadDir = t.TempDir()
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
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: decode: %v", method, url, err)
		}
	}
	return resp.StatusCode
}

// createRoom creates a room on the test pack as its showman.
func createRoom(t *testing.T, base string) joinResp {
	t.Helper()
	var packs []PackInfo
	call(t, "GET", base+"/api/packs", nil, &packs)
	packID := ""
	for _, p := range packs {
		if strings.HasSuffix(p.File, "test.siq") {
			packID = p.ID
		}
	}
	if packID == "" {
		t.Fatalf("test pack not listed: %+v", packs)
	}
	var res joinResp
	code := call(t, "POST", base+"/api/rooms", createReq{UserName: "Ведущий", PackID: packID, Role: game.RoleShowman}, &res)
	if code != http.StatusOK || res.Token == "" {
		t.Fatalf("create room: %d %+v", code, res)
	}
	return res
}
