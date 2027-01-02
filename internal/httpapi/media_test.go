package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// memberLogoURL returns the media URL a room member sees for the pack logo.
func memberLogoURL(t *testing.T, s *Server, room joinResp) string {
	t.Helper()
	s.mu.RLock()
	r := s.rooms[room.RoomID]
	s.mu.RUnlock()
	c := r.ClientByToken(room.Token)
	if c == nil {
		t.Fatal("creator is not a member")
	}
	u := r.View(c).Pack.Logo
	if u == "" {
		t.Fatal("view has no logo URL")
	}
	return u
}

func TestMediaNeedsRoomKey(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{})
	room := createRoom(t, ts.URL)
	if len(room.RoomID) != 32 {
		t.Errorf("room ID %q: want 128 bits (32 hex chars)", room.RoomID)
	}
	logo := memberLogoURL(t, s, room)

	u, err := url.Parse(logo)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	noKey := u.Path + "?p=" + url.QueryEscape(q.Get("p"))
	wrongKey := noKey + "&k=" + strings.Repeat("0", len(q.Get("k")))

	for _, c := range []struct {
		target string
		want   int
	}{
		{logo, http.StatusOK},
		{noKey, http.StatusForbidden},
		{wrongKey, http.StatusForbidden},
	} {
		if code, _ := fetch(t, ts.URL+c.target); code != c.want {
			t.Errorf("GET %s: status %d, want %d", c.target, code, c.want)
		}
	}
}

const (
	storedVideo   = "Video/stored.mp4"
	deflatedVideo = "Video/deflated.mp4"
)

// videoBytes returns n bytes that differ at every offset (each 8 bytes hold
// their own position), so data from a wrong place cannot pass for right.
func videoBytes(n int) []byte {
	b := make([]byte, 0, n)
	for len(b) < n {
		b = binary.BigEndian.AppendUint64(b, uint64(len(b)))
	}
	return b[:n]
}

// videoServer serves a room whose pack holds the same video stored and
// compressed. link returns the media URL of a file in the pack.
func videoServer(t *testing.T, opt *Options, data []byte) (link func(name string) string) {
	t.Helper()
	s, ts := newTestServer(t, opt)
	writePack(t, filepath.Join(s.opt.PacksDir, "video.siq"),
		packFile{storedVideo, zip.Store, data}, packFile{deflatedVideo, zip.Deflate, data})
	logo, err := url.Parse(memberLogoURL(t, s, createRoomWith(t, ts.URL, "video.siq")))
	if err != nil {
		t.Fatal(err)
	}
	return func(name string) string {
		q := logo.Query()
		q.Set("p", name)
		return ts.URL + logo.Path + "?" + q.Encode()
	}
}

// getRange makes a GET request, with a Range header unless rng is empty. The
// caller closes the body.
func getRange(t *testing.T, link, rng string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, link, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("request: %w", err)
	}
	if rng != "" {
		req.Header.Set("Range", rng)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get: %w", err)
	}
	return resp, nil
}

func TestMediaRanges(t *testing.T) {
	t.Parallel()
	const size = 3<<20 + 5
	const partial, invalid = http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable
	data := videoBytes(size)
	link := videoServer(t, &Options{}, data)
	whole := fmt.Sprintf("/%d", size)

	for _, c := range []struct {
		name, rng string
		want      mediaReply
	}{
		{"full", "", mediaReply{http.StatusOK, "", data}},
		{"start", "bytes=0-99", mediaReply{partial, "bytes 0-99" + whole, data[:100]}},
		{"middle", "bytes=2000003-2100000", mediaReply{partial, "bytes 2000003-2100000" + whole, data[2000003:2100001]}},
		{"open end", "bytes=3000000-", mediaReply{partial, "bytes 3000000-3145732" + whole, data[3000000:]}},
		{"last bytes", "bytes=-7", mediaReply{partial, "bytes 3145726-3145732" + whole, data[size-7:]}},
		{"list of ranges is ignored", "bytes=9-9,0-0", mediaReply{http.StatusOK, "", data}},
		{"past the end", "bytes=3145733-", mediaReply{invalid, "bytes *" + whole, nil}},
		{"malformed", "bytes=x-y", mediaReply{invalid, "", nil}},
	} {
		for _, file := range []string{storedVideo, deflatedVideo} {
			t.Run(c.name+" "+file, func(t *testing.T) {
				t.Parallel()
				resp, err := getRange(t, link(file), c.rng)
				if err != nil {
					t.Fatal(err)
				}
				defer closeBody(t, resp)
				c.want.check(t, resp)
			})
		}
	}
}

// mediaReply is an expected answer to a media request.
type mediaReply struct {
	code         int
	contentRange string
	body         []byte // nil for errors
}

func (want mediaReply) check(t *testing.T, resp *http.Response) {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want.code {
		t.Fatalf("status %d, want %d", resp.StatusCode, want.code)
	}
	// Every media response, errors included, stays sandboxed.
	headers := map[string]string{
		"Content-Range":           want.contentRange,
		"X-Content-Type-Options":  noSniff,
		"Content-Security-Policy": mediaCSP,
	}
	if want.body != nil {
		headers["Accept-Ranges"] = "bytes"
		headers["Content-Type"] = "video/mp4"
		if !bytes.Equal(body, want.body) {
			t.Errorf("wrong body: %d bytes, want %d", len(body), len(want.body))
		}
	}
	for name, v := range headers {
		if got := resp.Header.Get(name); got != v {
			t.Errorf("%s: %q, want %q", name, got, v)
		}
	}
}

func TestMediaMissingFile(t *testing.T) {
	t.Parallel()
	link := videoServer(t, &Options{}, nil)
	if code, _ := fetch(t, link("Video/none.mp4")); code != http.StatusNotFound {
		t.Errorf("status %d, want %d", code, http.StatusNotFound)
	}
}

// TestMediaConcurrent: players seeking in one file at the same time each get
// their own part.
func TestMediaConcurrent(t *testing.T) {
	t.Parallel()
	data := videoBytes(2 << 20)
	link := videoServer(t, &Options{}, data)

	var wg sync.WaitGroup
	for i := range 24 {
		file := storedVideo
		if i%2 == 0 {
			file = deflatedVideo
		}
		from := i * 80_001
		wg.Go(func() {
			resp, err := getRange(t, link(file), fmt.Sprintf("bytes=%d-", from))
			if err != nil {
				t.Error(err)
				return
			}
			defer closeBody(t, resp)
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Error(err)
			}
			if !bytes.Equal(body, data[from:]) {
				t.Errorf("%s from %d: wrong body, %d bytes", file, from, len(body))
			}
		})
	}
	wg.Wait()
}

// TestMediaMemoryStaysFlat counts every byte allocated (client included)
// while a big file is sent whole and in part.
//
//nolint:paralleltest // счётчик памяти общий на процесс, соседние тесты сбили бы замер
func TestMediaMemoryStaysFlat(t *testing.T) {
	const (
		size  = 32 << 20
		limit = 4 << 20 // for all requests to one file together
	)
	link := videoServer(t, &Options{}, make([]byte, size))
	for _, file := range []string{storedVideo, deflatedVideo} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for _, rng := range []string{"", "bytes=0-", fmt.Sprintf("bytes=%d-", size-100), "bytes=1000-2000"} {
			resp, err := getRange(t, link(file), rng)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.Copy(io.Discard, resp.Body); err != nil {
				t.Error(err)
			}
			closeBody(t, resp)
		}
		runtime.ReadMemStats(&after)
		used := after.TotalAlloc - before.TotalAlloc
		t.Logf("%s: %d KB allocated for 4 requests to a %d MB file", file, used>>10, size>>20)
		if used > limit {
			t.Errorf("%s: %d bytes allocated, want at most %d", file, used, limit)
		}
	}
}

// TestLongVideoNotCutOff: Timeouts.Media limits a stall, not the whole
// response, so a client that keeps reading slowly gets the entire file.
//
//nolint:paralleltest // проверяет таймауты в доли секунды, соседние тесты сбили бы замеры
func TestLongVideoNotCutOff(t *testing.T) {
	// Far more than socket buffers hold, so the server is still sending
	// when Timeouts.Media has long passed.
	const size = 32 << 20
	link := videoServer(t, &Options{Timeouts: tinyTimeouts()}, make([]byte, size))
	resp, err := getRange(t, link(deflatedVideo), "bytes=0-")
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp)
	const pieces = 20
	start := time.Now()
	for i := range pieces {
		if _, err := io.CopyN(io.Discard, resp.Body, size/pieces); err != nil {
			t.Fatalf("piece %d, after %v: %v", i, time.Since(start), err)
		}
		time.Sleep(tinyTimeouts().Media / 8)
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatal(err)
	}
}

// TestTricklingClientCutOff: accepting a few bytes now and then does not hold
// the connection for ever either, and a player gets the rest with Range.
//
//nolint:paralleltest // проверяет таймауты в доли секунды, соседние тесты сбили бы замеры
func TestTricklingClientCutOff(t *testing.T) {
	timeouts := tinyTimeouts()
	timeouts.MediaTotal = 500 * time.Millisecond
	data := videoBytes(32 << 20)
	link := videoServer(t, &Options{Timeouts: timeouts}, data)
	resp, err := getRange(t, link(storedVideo), "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp)
	var got bytes.Buffer
	for start := time.Now(); time.Since(start) < 2*timeouts.MediaTotal; time.Sleep(20 * time.Millisecond) {
		if _, err = io.CopyN(&got, resp.Body, 1<<10); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = io.Copy(&got, resp.Body); err == nil {
		t.Fatalf("got all %d bytes, want the connection dropped after %v", got.Len(), timeouts.MediaTotal)
	}
	// A busy machine may not send the rest within MediaTotal either; a player
	// then asks again, and every request must bring something.
	for got.Len() < len(data) {
		rest, err := getRange(t, link(storedVideo), fmt.Sprintf("bytes=%d-", got.Len()))
		if err != nil {
			t.Fatal(err)
		}
		n, err := io.Copy(&got, rest.Body)
		closeBody(t, rest)
		if n == 0 {
			t.Fatalf("nothing more after %d bytes: %v", got.Len(), err)
		}
	}
	if !bytes.Equal(got.Bytes(), data) {
		t.Error("the resumed file differs from the original")
	}
}

// TestMediaPerAddress: one address cannot take all connections; the others
// and the same address a moment later are served.
func TestMediaPerAddress(t *testing.T) {
	t.Parallel()
	opt := &Options{ClientIPHeader: testIPHeader, Limits: Limits{MediaPerAddr: 2}}
	link := videoServer(t, opt, make([]byte, 32<<20))(storedVideo)
	greedy, other := caller{ip: homeA}, caller{ip: homeB}

	open := make([]*http.Response, 2)
	for i := range open {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, link, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(testIPHeader, greedy.ip)
		resp, err := http.DefaultClient.Do(req) //nolint:bodyclose // не читаем: сервер ещё отправляет; закрывается ниже
		if err != nil {
			t.Fatal(err)
		}
		open[i] = resp
	}
	small := strings.Replace(link, url.QueryEscape(storedVideo), url.QueryEscape("Images/pic.png"), 1)
	code, header := request(t, greedy, http.MethodGet, small, nil, nil)
	wantTooMany(t, code, header)
	if code := callAs(t, other, http.MethodGet, small, nil, nil); code != http.StatusOK {
		t.Errorf("another address: %d", code)
	}
	for _, resp := range open {
		closeBody(t, resp)
	}
	waitFor(t, func() bool {
		return callAs(t, greedy, http.MethodGet, small, nil, nil) == http.StatusOK
	})
}

// TestFullRoomSeeksOneVideo: a full room asking for the end of one compressed
// video at once waits its turn to unpack, and everybody gets it.
func TestFullRoomSeeksOneVideo(t *testing.T) {
	t.Parallel()
	data := videoBytes(3 << 20)
	for name, opt := range map[string]*Options{
		"one home":    {ClientIPHeader: testIPHeader, Limits: Limits{Unpack: 1}},
		"many homes":  {ClientIPHeader: testIPHeader, Limits: Limits{Unpack: 4}},
		"no IP known": {Limits: Limits{Unpack: 2}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			link := videoServer(t, opt, data)(deflatedVideo)
			var wg sync.WaitGroup
			for i := range 24 {
				ip := homeA
				if name == "many homes" {
					ip = fmt.Sprintf("198.51.100.%d", i+1)
				}
				wg.Go(func() { checkTail(t, link, ip, data) })
			}
			wg.Wait()
		})
	}
}

// checkTail asks for the last kilobyte of data at link.
func checkTail(t *testing.T, link, ip string, data []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, link, http.NoBody)
	if err != nil {
		t.Error(err)
		return
	}
	req.Header.Set(testIPHeader, ip)
	req.Header.Set("Range", "bytes=-1024")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return
	}
	defer closeBody(t, resp)
	body, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Equal(body, data[len(data)-1024:]) {
		t.Errorf("status %d, %d bytes, err %v", resp.StatusCode, len(body), err)
	}
}

// TestStalledVideoCutOff: a client that stops reading does not hold the
// connection for ever.
//
//nolint:paralleltest // проверяет таймауты в доли секунды, соседние тесты сбили бы замеры
func TestStalledVideoCutOff(t *testing.T) {
	timeouts := tinyTimeouts()
	timeouts.Media = 200 * time.Millisecond
	link := videoServer(t, &Options{Timeouts: timeouts}, make([]byte, 32<<20))
	resp, err := getRange(t, link(storedVideo), "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp)
	time.Sleep(5 * timeouts.Media)
	if n, err := io.Copy(io.Discard, resp.Body); err == nil {
		t.Errorf("got all %d bytes after a stall, want the connection dropped", n)
	}
}
