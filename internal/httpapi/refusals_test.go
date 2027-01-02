package httpapi_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"svoyak/internal/httpapi"
)

// laterFields are fields of error bodies that came after these tests. They
// are left out of the comparison, everything else in a body is exact. SAN-59
// is going to add "errorId" and "params" here.
func laterFields() []string { return nil }

// refusal is all there is to an answer, but for Date and Content-Length.
type refusal struct {
	status int
	header map[string]string
	body   string
}

// refuse is an ordinary refusal: headers are added to the usual ones.
func refuse(status int, text string, headers ...string) refusal {
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(text)
	r := refusal{status, map[string]string{
		contentType:              jsonType,
		"Referrer-Policy":        "same-origin",
		"X-Content-Type-Options": "nosniff",
	}, `{"error":"` + quoted + `"}` + "\n"}
	for pair := range slices.Chunk(headers, 2) {
		r.header[pair[0]] = pair[1]
	}
	return r
}

// bad is a refusal of a request that makes no sense.
func bad(text string, headers ...string) refusal {
	return refuse(http.StatusBadRequest, text, headers...)
}

// tooMany is a refusal by a limit, seconds is how long to wait.
func tooMany(text, seconds string, headers ...string) refusal {
	return refuse(http.StatusTooManyRequests, text, append(headers, "Retry-After", seconds)...)
}

// without takes the named fields out of a JSON object and leaves the rest as
// it was, byte for byte.
func without(t *testing.T, body string, fields []string) string {
	t.Helper()
	if len(fields) == 0 || !strings.HasPrefix(body, "{") {
		return body
	}
	dec := json.NewDecoder(strings.NewReader(body))
	var kept []string
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	for dec.More() {
		from := dec.InputOffset()
		name, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			t.Fatal(err)
		}
		if s, ok := name.(string); !ok || !slices.Contains(fields, s) {
			kept = append(kept, strings.TrimPrefix(body[from:dec.InputOffset()], ","))
		}
	}
	return "{" + strings.Join(kept, ",") + body[dec.InputOffset():]
}

func TestLaterFieldsAreLeftOut(t *testing.T) {
	t.Parallel()
	const body = `{"error":"а, \"б\"","errorId":"x","code":"answerSent","params":{"min":600,"error":"в"}}` + "\n"
	for want, fields := range map[string][]string{
		body: nil,
		`{"error":"а, \"б\"","code":"answerSent"}` + "\n":                                  {"errorId", "params"},
		`{"error":"а, \"б\"","code":"answerSent","params":{"min":600,"error":"в"}}` + "\n": {"errorId"},
	} {
		if got := without(t, body, fields); got != want {
			t.Errorf("without %v: %s", fields, got)
		}
	}
}

func (r refusal) check(t *testing.T, got answer) {
	t.Helper()
	if got.status != r.status {
		t.Errorf("status %d, want %d", got.status, r.status)
	}
	if header := flat(got.header); !maps.Equal(header, r.header) {
		t.Errorf("headers\n%v, want\n%v", header, r.header)
	}
	if body := without(t, got.body, laterFields()); body != r.body {
		t.Errorf("body\n%s, want\n%s", body, r.body)
	}
}

// refusalCase is a request the server refuses.
type refusalCase struct {
	name string
	opt  httpapi.Options
	send func(b *bench) answer
	want refusal
}

func runRefusals(t *testing.T, cases []refusalCase) {
	t.Helper()
	for i := range cases {
		c := &cases[i]
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				c.want.check(t, c.send(newBench(t, &c.opt)))
			})
		})
	}
}

// twice sends the request again and returns the second answer.
func twice(method, path, body string, headers ...string) func(b *bench) answer {
	return func(b *bench) answer {
		b.call(method, path, body, headers...)
		return b.call(method, path, body, headers...)
	}
}

func once(method, path, body string, headers ...string) func(b *bench) answer {
	return func(b *bench) answer { return b.call(method, path, body, headers...) }
}

// inRoom sends the request to the room; path starts after its address.
func inRoom(method, path, body string, headers ...string) func(b *bench) answer {
	return func(b *bench) answer {
		b.open()
		return b.call(method, b.room+path, body, headers...)
	}
}

const (
	contentType = "Content-Type"
	jsonType    = "application/json; charset=utf-8"

	get, post = http.MethodGet, http.MethodPost

	rightKey  = "example-host-key"
	keyHeader = "X-Host-Key"

	goodRoom = `{"userName":"Ведущий","packId":"` + packID + `"}`
	badJSON  = "Некорректный запрос"
	stranger = "Вы не участник этой комнаты"
	noRoom   = "Комната не найдена"
)

// slowly is a limit of one request in d.
func slowly(d time.Duration) httpapi.Rate { return httpapi.Rate{Burst: 1, Every: d} }

func TestLimitAndKeyRefusals(t *testing.T) {
	t.Parallel()
	const noKey = "Нужен ключ хозяина: он показан в окне, где запущен сервер"
	withKey := httpapi.Options{HostKey: rightKey}
	closed := [][2]string{{post, "/api/host"}, {get, apiPacks}, {post, apiPacks}, {get, apiRooms}, {post, apiRooms}}
	cases := make([]refusalCase, 0, len(closed))
	for _, r := range closed {
		cases = append(cases, refusalCase{
			"no key for " + r[0] + " " + r[1], withKey, once(r[0], r[1], ""),
			refuse(http.StatusUnauthorized, noKey, "Connection", "close"),
		})
	}
	runRefusals(t, cases)
	runRefusals(t, []refusalCase{
		{
			"too many calls",
			httpapi.Options{Limits: httpapi.Limits{Call: slowly(90 * time.Second)}},
			twice(get, "/api/timers", ""),
			tooMany("Слишком много запросов. Попробуйте через 2 мин", "90", "Connection", "close"),
		},
		{
			"too many actions",
			httpapi.Options{Limits: httpapi.Limits{Action: slowly(time.Minute)}},
			twice(post, apiRooms+"/none/action", ""),
			tooMany("Слишком много запросов. Попробуйте через 60 с", "60", "Connection", "close"),
		},
		{
			"wrong key", withKey, once(post, "/api/host", "", keyHeader, "wrong"),
			refuse(http.StatusUnauthorized, "Неверный ключ хозяина", "Connection", "close"),
		},
		{
			"too many wrong keys",
			httpapi.Options{HostKey: rightKey, Limits: httpapi.Limits{HostKey: slowly(1500 * time.Millisecond)}},
			twice(post, "/api/host", "", keyHeader, "wrong"),
			tooMany("Слишком много неверных ключей. Попробуйте через 2 с", "2", "Connection", "close"),
		},
	})
}

const (
	boundary = "pinned"
	formType = "multipart/form-data; boundary=" + boundary
)

// form is a form with one file, not finished yet.
func form(field, file string, data []byte) string {
	return "--" + boundary + "\r\nContent-Disposition: form-data; name=\"" + field + "\"; filename=\"" + file +
		"\"\r\n\r\n" + string(data)
}

const formEnd = "\r\n--" + boundary + "--\r\n"

func uploadOf(data []byte) func(b *bench) answer {
	return once(post, apiPacks, form("file", "pack.siq", data)+formEnd, contentType, formType)
}

// packOf is a pack with this content.xml.
func packOf(t *testing.T, content string) []byte {
	t.Helper()
	return zipOf(t, map[string]string{contentFile: content})
}

// declaring is an archive whose files claim to unpack to this size.
func declaring(t *testing.T, size uint64, files ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range files {
		if _, err := zw.CreateRaw(&zip.FileHeader{Name: name, UncompressedSize64: size}); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// halfUpload sends the beginning of a pack, and the rest when finish is called.
func halfUpload(b *bench, data []byte) (finish func() answer) {
	b.t.Helper()
	body, rest := io.Pipe()
	req := b.request(post, apiPacks, "", contentType, formType)
	req.Body, req.ContentLength = body, -1
	got := make(chan answer)
	go func() { got <- b.send(req) }()
	start := form("file", "pack.siq", data)
	if _, err := io.WriteString(rest, start[:len(start)/2]); err != nil {
		b.t.Error(err)
	}
	synctest.Wait()
	return func() answer {
		if _, err := io.WriteString(rest, start[len(start)/2:]+formEnd); err != nil {
			b.t.Error(err)
		}
		if err := rest.Close(); err != nil {
			b.t.Error(err)
		}
		return <-got
	}
}

func TestUploadRefusals(t *testing.T) {
	t.Parallel()
	good := packOf(t, pinnedPack)
	overloaded := tooMany("Сервер перегружен загрузками. Попробуйте через 60 с", "60")
	runRefusals(t, []refusalCase{
		{
			"too many at once",
			httpapi.Options{Limits: httpapi.Limits{UploadsPerAddr: 1}},
			func(b *bench) answer {
				finish := halfUpload(b, good)
				defer func() {
					if a := finish(); a.status != http.StatusOK {
						b.t.Errorf("the first upload: %+v", a)
					}
				}()
				return uploadOf(good)(b)
			},
			tooMany("Слишком много загрузок одновременно. Попробуйте через 10 с", "10"),
		},
		{
			"too many",
			httpapi.Options{Limits: httpapi.Limits{Upload: slowly(2 * time.Minute)}},
			twice(post, apiPacks, ""), tooMany("Слишком много загрузок. Попробуйте через 2 мин", "120"),
		},
		{
			"too big",
			httpapi.Options{MaxUpload: 2 << 20},
			uploadOf(make([]byte, 2<<20)),
			refuse(http.StatusRequestEntityTooLarge, "Пакет больше 2 МБ", "Connection", "close"),
		},
		{
			"too many packs",
			httpapi.Options{MaxUploads: 1},
			func(b *bench) answer { uploadOf(good)(b); return uploadOf(good)(b) }, overloaded,
		},
		{"no space", httpapi.Options{MaxStored: 10}, uploadOf(good), overloaded},
		{
			"no folder",
			httpapi.Options{},
			func(b *bench) answer {
				if err := os.Remove(b.opt.UploadDir); err != nil {
					b.t.Fatal(err)
				}
				return hidePaths(b, uploadOf(good)(b))
			},
			bad("создать файл: open UPLOADS/u-ID.siq: no such file or directory"),
		},
	})
}

func TestUploadFormRefusals(t *testing.T) {
	t.Parallel()
	good := packOf(t, pinnedPack)
	runRefusals(t, []refusalCase{
		{"not a form", httpapi.Options{}, once(post, apiPacks, "{}"), bad("Ожидается файл .siq")},
		{
			"no file",
			httpapi.Options{},
			once(post, apiPacks, form("other", "pack.siq", nil)+formEnd, contentType, formType), bad("Файл не передан"),
		},
		{
			"another type",
			httpapi.Options{},
			once(post, apiPacks, form("file", "pack.zip", nil)+formEnd, contentType, formType),
			bad("Нужен файл с расширением .siq"),
		},
		{
			"cut off",
			httpapi.Options{},
			once(post, apiPacks, form("file", "pack.siq", good), contentType, formType),
			bad("сохранить файл: unexpected EOF"),
		},
	})
}

// hidePaths puts names in place of folders and IDs that differ in every test.
// That the answer shows them at all is today's behaviour, not a promise.
func hidePaths(b *bench, a answer) answer {
	a.body = strings.NewReplacer(b.opt.UploadDir, "UPLOADS", b.opt.PacksDir, "PACKS").Replace(a.body)
	a.body = regexp.MustCompile(`u-[0-9a-f]{32}`).ReplaceAllString(a.body, "u-ID")
	return a
}

func TestBadPackRefusals(t *testing.T) {
	t.Parallel()
	const theme = `<round name="Р"><themes><theme name="Т">`
	packs := []struct {
		name string
		pack []byte
		want string
	}{
		{"not an archive", []byte("text"), "siq: open UPLOADS/u-ID.siq: zip: not a valid zip file"},
		{"no content", declaring(t, 0, "other.xml"), "siq: content.xml not found"},
		{"bad XML", packOf(t, "<package>"), "siq: parse content.xml: XML syntax error on line 1: unexpected EOF"},
		{"big content", declaring(t, 16<<20+1, contentFile), "siq: content.xml: 16777217 bytes, limit 16777216"},
		{"big file", declaring(t, 256<<20+1, "a.mp4"), "siq: a.mp4: 268435457 bytes unpacked, limit 268435456"},
		{"big archive", declaring(t, 256<<20, "1", "2", "3", "4", "5"), "siq: archive unpacks to over 1073741824 bytes"},
		{"no rounds", packOf(t, "<package/>"), "пакет некорректен:\nв пакете нет раундов"},
		{
			"bad rounds",
			packOf(t, `<package><rounds><round name="А" type="x"/><round name="Б" type="final"/>`+theme+
				`</theme></themes></round></rounds></package>`),
			"пакет некорректен:\nраунд 1 «А»: неизвестный тип раунда \"x\"\nраунд 1 «А»: нет тем\n" +
				"раунд 2 «Б»: в финальном раунде нет тем\nраунд 3 «Р», тема «Т»: нет вопросов",
		},
		{
			"bad questions",
			packOf(t, `<package><rounds>`+theme+`<questions><question type="x"/>`+strings.Repeat("<question/>", 3)+
				`</questions></theme></themes></round></rounds></package>`),
			"пакет некорректен:\nраунд 1 «Р», тема «Т», вопрос 1: неизвестный тип вопроса \"x\"\n" +
				"раунд 1 «Р», тема «Т», вопрос 2: нет текста вопроса\n" +
				"раунд 1 «Р», тема «Т», вопрос 2: нет правильного ответа\n" +
				"раунд 1 «Р», тема «Т», вопрос 3: нет текста вопроса\n" +
				"раунд 1 «Р», тема «Т», вопрос 3: нет правильного ответа\n…и ещё 2",
		},
	}
	cases := make([]refusalCase, 0, len(packs))
	for _, c := range packs {
		cases = append(cases, refusalCase{
			c.name,
			httpapi.Options{},
			func(b *bench) answer { return hidePaths(b, uploadOf(c.pack)(b)) },
			bad("Не удалось прочитать пакет: " + c.want),
		})
	}
	runRefusals(t, cases)
}

func TestCreateRefusals(t *testing.T) {
	t.Parallel()
	runRefusals(t, []refusalCase{
		{
			"too many new rooms",
			httpapi.Options{Limits: httpapi.Limits{Create: slowly(time.Hour)}},
			twice(post, apiRooms, goodRoom), tooMany("Слишком много новых комнат. Попробуйте через 60 мин", "3600"),
		},
		{
			"server full",
			httpapi.Options{Limits: httpapi.Limits{Rooms: 1}},
			twice(post, apiRooms, goodRoom), tooMany("На сервере слишком много комнат. Попробуйте через 60 с", "60"),
		},
		{
			"too many own rooms",
			httpapi.Options{Limits: httpapi.Limits{RoomsPerAddr: 1}},
			twice(post, apiRooms, goodRoom),
			tooMany("Вы создали слишком много комнат, пустые скоро удалятся. Попробуйте через 60 с", "60"),
		},
		{"not JSON", httpapi.Options{}, once(post, apiRooms, "{"), bad(badJSON)},
		{
			"body too big",
			httpapi.Options{},
			once(post, apiRooms, `{"roomName":"`+strings.Repeat("a", 1<<20)+`"}`),
			bad(badJSON, "Connection", "close"),
		},
		{"no name", httpapi.Options{}, once(post, apiRooms, `{"packId":"`+packID+`"}`), bad("Введите имя")},
		{"no pack", httpapi.Options{}, once(post, apiRooms, `{"packId":"none"}`), bad("Пакет не найден")},
		{
			"broken pack",
			httpapi.Options{},
			func(b *bench) answer {
				writeFile(b.t, filepath.Join(b.opt.PacksDir, "broken.siq"), []byte("text"))
				var packs []struct{ ID, File string }
				b.decode(b.call(get, apiPacks, ""), &packs)
				for _, p := range packs {
					if p.File == "broken.siq" {
						return hidePaths(b, b.call(post, apiRooms, `{"packId":"`+p.ID+`"}`))
					}
				}
				b.t.Fatal("the pack is not listed")
				return answer{}
			},
			bad("Пакет не открывается: siq: open PACKS/broken.siq: zip: not a valid zip file"),
		},
	})
}

func TestTimerRefusals(t *testing.T) {
	t.Parallel()
	texts := map[string]string{
		`{"preset":"x"}`:                  "Неизвестный набор таймеров",
		`{"preset":"custom"}`:             "Укажите свои значения таймеров",
		`{"preset":"custom","custom":{}}`: "Недопустимое время: время на кнопку — от 2 до 60 с",
		customTimers("answer", "301"):     "Недопустимое время: устный ответ — от 5 до 300 с",
		customTimers("answerShow", "61"):  "Недопустимое время: показ правильного ответа — от 2 до 60 с",
		customTimers("written", "601"):    "Недопустимое время: письменный ответ — от 10 до 600 с",
		customTimers("finalStake", "301"): "Недопустимое время: ставка в финале — от 10 до 300 с",
		customTimers("final", "9"):        "Недопустимое время: ответ в финале — от 10 до 600 с",
	}
	cases := make([]refusalCase, 0, len(texts))
	for timers, text := range texts {
		cases = append(cases, refusalCase{
			"timers " + timers, httpapi.Options{}, once(post, apiRooms, `{"timers":`+timers+`}`), bad(text),
		})
	}
	runRefusals(t, cases)
}

// customTimers are good except for one.
func customTimers(field, value string) string {
	good := `"button":10,"answer":10,"answerShow":10,"written":10,"finalStake":10,"final":10`
	return `{"preset":"custom","custom":{` + strings.Replace(good, `"`+field+`":10`, `"`+field+`":`+value, 1) + `}}`
}

const (
	csp     = "Content-Security-Policy"
	sandbox = "sandbox allow-scripts"
)

func TestJoinRefusals(t *testing.T) {
	t.Parallel()
	const join = `{"userName":"Анна","password":"wrong"}`
	missing := refuse(http.StatusNotFound, noRoom)
	runRefusals(t, []refusalCase{
		{"no room", httpapi.Options{}, once(get, apiRooms+"/none", ""), missing},
		{"no room to join", httpapi.Options{}, once(post, apiRooms+"/none/join", ""), missing},
		{"no room to watch", httpapi.Options{}, once(get, apiRooms+"/none/events", ""), missing},
		{"no room to play in", httpapi.Options{}, once(post, apiRooms+"/none/action", ""), missing},
		{
			"no room with files",
			httpapi.Options{},
			once(get, apiRooms+"/none/media", ""),
			refuse(http.StatusNotFound, noRoom, csp, sandbox),
		},
		{
			"joining too often",
			httpapi.Options{Limits: httpapi.Limits{Join: slowly(3 * time.Second)}},
			func(b *bench) answer { b.open(); return twice(post, b.room+"/join", join)(b) },
			tooMany("Слишком много попыток входа. Попробуйте через 3 с", "3"),
		},
		{
			"guessing the password",
			httpapi.Options{Limits: httpapi.Limits{Password: slowly(10 * time.Second)}},
			func(b *bench) answer { b.open(); return twice(post, b.room+"/join", join)(b) },
			tooMany("Слишком много неверных паролей. Попробуйте через 10 с", "10"),
		},
		{"joining not in JSON", httpapi.Options{}, inRoom(post, "/join", "{"), bad(badJSON)},
		{"wrong password", httpapi.Options{}, inRoom(post, "/join", join), refuse(http.StatusForbidden, "Неверный пароль")},
		{
			"joining without a name",
			httpapi.Options{},
			inRoom(post, "/join", `{"userName":" ","password":"`+roomPassword+`"}`),
			bad("Введите имя"),
		},
	})
}

func TestWatchAndPlayRefusals(t *testing.T) {
	t.Parallel()
	runRefusals(t, []refusalCase{
		{
			"watching from another site",
			httpapi.Options{},
			inRoom(get, "/events", "", "Sec-Fetch-Site", "cross-site"),
			refuse(http.StatusForbidden, "Запрос с другого сайта"),
		},
		{"a stranger watching", httpapi.Options{}, inRoom(get, "/events", ""), refuse(http.StatusForbidden, stranger)},
		{
			"too many pages",
			httpapi.Options{Limits: httpapi.Limits{StreamsPerAddr: 1}},
			func(b *bench) answer {
				b.open()
				b.enter(host)
				return b.call(get, b.room+"/events?client="+b.people[host].id, "", "Cookie", b.people[host].cookie)
			},
			tooMany("Слишком много открытых страниц игры. Попробуйте через 10 с", "10"),
		},
		{"a stranger playing", httpapi.Options{}, inRoom(post, "/action", "{}"), refuse(http.StatusForbidden, stranger)},
		{
			"playing not in JSON",
			httpapi.Options{},
			func(b *bench) answer { b.open(); b.meet(host); return b.act(move{host, "{"}) }, bad(badJSON),
		},
	})
}

func TestMediaRefusals(t *testing.T) {
	t.Parallel()
	runRefusals(t, []refusalCase{
		{
			"files without the key",
			httpapi.Options{},
			inRoom(get, "/media?k=wrong", ""),
			refuse(http.StatusForbidden, "Нет доступа к файлам комнаты", csp, sandbox),
		},
		{
			"no file",
			httpapi.Options{},
			func(b *bench) answer { return b.call(get, b.media("Images/none.png"), "") },
			refuse(http.StatusNotFound, `файл "Images/none.png" не найден в пакете`, csp, sandbox),
		},
		{
			"unreadable file",
			httpapi.Options{PacksDir: strangePack(t)},
			func(b *bench) answer { return b.call(get, b.media(pictureFile), "") },
			refuse(http.StatusNotFound,
				`файл "Images/pic.png": siq: open media "Images/pic.png": zip: unsupported compression algorithm`, csp, sandbox),
		},
		{
			"too many files at once",
			httpapi.Options{Limits: httpapi.Limits{MediaPerAddr: 1}},
			func(b *bench) answer {
				file := b.media(bigFile)
				first, err := b.client.Do(b.request(get, file, "")) // and is in no hurry to read it
				if err != nil {
					b.t.Fatal(err)
				}
				defer b.close(first)
				return b.call(get, file, "")
			},
			tooMany("Слишком много файлов одновременно. Попробуйте через 10 с", "10", csp, sandbox),
		},
		{
			"no such part of a file",
			httpapi.Options{},
			func(b *bench) answer { return b.call(get, b.media(pictureFile), "", "Range", "bytes=100-") },
			refusal{http.StatusRequestedRangeNotSatisfiable, map[string]string{
				"Content-Range": "bytes */7", csp: sandbox, contentType: "text/plain; charset=utf-8",
				"Referrer-Policy": "same-origin", "X-Content-Type-Options": "nosniff",
			}, "invalid range: failed to overlap\n"},
		},
	})
}

// media opens the room and returns the address of a file in its pack.
func (b *bench) media(file string) string {
	b.t.Helper()
	b.gather()
	b.play(move{host, doStart}, move{host, doNext}, move{host, pickPicture})
	v := b.view(host)
	if len(v.Question.Content) != 1 {
		b.t.Fatalf("no picture in %+v", v)
	}
	return strings.Replace(v.Question.Content[0].URL, "Images%2Fpic.png", file, 1)
}

// strangePack is a folder with the pack, in which the picture is compressed
// in a way nobody knows.
func strangePack(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	content, err := zw.Create(contentFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(content, pinnedPack); err != nil {
		t.Fatal(err)
	}
	if _, err := zw.CreateRaw(&zip.FileHeader{Name: pictureFile, Method: 99}); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, packFileName), buf.Bytes())
	return dir
}

// plainWriter is a connection that cannot send a response in parts.
type plainWriter struct{ http.ResponseWriter }

// record asks the server past the network.
func record(b *bench, req *http.Request) answer {
	rec := httptest.NewRecorder()
	req.RemoteAddr = "127.0.0.1:3"
	b.srv.ServeHTTP(plainWriter{rec}, req)
	return answer{rec.Code, rec.Header(), rec.Body.String()}
}

func TestStoppingRefusals(t *testing.T) {
	t.Parallel()
	stopping := refuse(http.StatusConflict, "Сервер останавливается")
	stopped := refuse(http.StatusServiceUnavailable, "Сервер остановлен")
	stopped.header = map[string]string{contentType: jsonType} // before all the others are set
	runRefusals(t, []refusalCase{
		{
			"no streaming",
			httpapi.Options{},
			func(b *bench) answer {
				b.open()
				b.meet(host)
				return record(b, b.request(get, b.room+"/events?client="+b.people[host].id, "", "Cookie", b.people[host].cookie))
			},
			refuse(http.StatusInternalServerError, "Потоковая передача не поддерживается"),
		},
		{
			"stopped",
			httpapi.Options{},
			func(b *bench) answer { b.stop(); return record(b, b.request(get, "/api/host", "")) }, stopped,
		},
		{
			// A move that was on its way when the server began to stop.
			"stopping",
			httpapi.Options{SaveDir: t.TempDir()},
			func(b *bench) answer {
				b.gather()
				body, rest := io.Pipe()
				req := b.request(post, b.room+"/action", "", "Authorization", "Bearer "+b.people[host].token)
				req.Body, req.ContentLength = body, -1
				got := make(chan answer)
				go func() { got <- b.send(req) }()
				synctest.Wait()
				go b.stop()
				synctest.Wait()
				if _, err := io.WriteString(rest, doStart); err != nil {
					b.t.Error(err)
				}
				if err := rest.Close(); err != nil {
					b.t.Error(err)
				}
				return <-got
			},
			stopping.with("Connection", "close"),
		},
	})
}

func (r refusal) with(name, value string) refusal {
	r.header[name] = value
	return r
}

// TestUnknownAddressGetsPage: the server has no refusal for an address or a
// method it does not know, not even under /api.
func TestUnknownAddressGetsPage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, &httpapi.Options{})
		for _, r := range [][2]string{{get, "/api/none"}, {http.MethodDelete, apiRooms}, {get, "/none"}} {
			if a := b.call(r[0], r[1], ""); a.status != http.StatusOK || a.body != "the page" {
				t.Errorf("%v: %+v", r, a)
			}
		}
	})
}

// scene is a moment of the game and what nobody may do in it. Moves that are
// refused change nothing, so one game is enough for all of them.
type scene struct {
	name    string
	before  []move
	refused []refusedMove
}

type refusedMove struct {
	who, action, text string
}

// chosen starts the game, and Anna wins the right to choose and 100 points.
func chosen(more ...move) []move {
	return append([]move{
		{host, doStart},
		{host, doNext},
		{host, pickSimple},
		{host, openButtons},
		{anna, doBuzz},
		{host, judgeRight},
		{host, doNext},
	}, more...)
}

const (
	notNow    = "Сейчас это действие недоступно"
	notYou    = "Сейчас не ваш ход"
	late      = "Ответ не принят: сейчас отвечаете не вы"
	started   = "Вопрос уже начался"
	isLoading = "Вопрос ещё загружается"
	noPlayer  = "Нет такого игрока"
	timerGone = "Этот таймер уже закончился"
)

func TestActionRefusals(t *testing.T) {
	t.Parallel()
	for _, s := range slices.Concat(tableScenes(), questionScenes(), finalScenes()) {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := newBench(t, &httpapi.Options{})
				b.gather()
				b.play(s.before...)
				for _, r := range s.refused {
					if r.text == "" {
						b.play(move{r.who, r.action})
						continue
					}
					want := refuse(http.StatusConflict, r.text)
					if r.text == answerSent {
						want.body = `{"error":"` + r.text + `","code":"answerSent"}` + "\n"
					}
					t.Log(r.who, r.action)
					want.check(t, b.act(move{r.who, r.action}))
				}
			})
		})
	}
}

// tableScenes are about places at the table, the clock and choosing.
func tableScenes() []scene {
	lobby := scene{name: "lobby", refused: []refusedMove{
		{anna, doStart, "Начать игру может создатель комнаты или ведущий"},
		{anna, doPause, "Это может сделать только ведущий"},
		{anna, `{"type":"none"}`, "Неизвестное действие"},
		{anna, `{"type":"seat","role":"showman"}`, "Место ведущего занято"},
		{anna, `{"type":"seat","role":"player","seat":1}`, "Место занято"},
		{anna, `{"type":"seat","role":"none"}`, "Неизвестная роль"},
		{anna, `{"type":"voteShowman"}`, "Это голосование уже закончилось"},
		{anna, sayAnswer, late},
		{anna, `{"type":"ready"}`, started},
		{host, `{"type":"begin"}`, started},
		{host, `{"type":"addTime"}`, timerGone},
		{host, `{"type":"setScore","seat":3}`, noPlayer},
		{host, `{"type":"freeSeat","seat":3}`, noPlayer},
		{host, `{"type":"freeSeat","name":"Вера"}`, "Этого игрока на месте уже нет"},
		{host, `{"type":"freeSeat","name":"Анна"}`, "Игрок уже вернулся"},
	}}
	for _, action := range []string{
		"restart", "pick", "transfer", "secretPrice", "bid", "openButtons", "judge", "skip", "next", "nextRound",
		"writeAnswer", "judgeWritten", "removeTheme", "stake", "pause",
	} {
		lobby.refused = append(lobby.refused, refusedMove{host, `{"type":"` + action + `"}`, notNow})
	}
	intro := scene{name: "round intro", before: []move{{host, doStart}}}
	for range 12 {
		intro.before = append(intro.before, move{host, addTime})
	}
	intro.refused = []refusedMove{
		{host, doStart, notNow},
		{host, addTime, "Больше времени к этому таймеру не добавить — поставьте паузу"},
	}
	return []scene{
		lobby, intro,
		{"no players", []move{
			{anna, standUp},
			{boris, standUp},
			{clara, standUp},
		}, []refusedMove{{host, doStart, "Нужен хотя бы один игрок"}}},
		{"no showman", []move{
			{host, standUp},
		}, []refusedMove{{host, doStart, "Нужен ведущий — займите место ведущего"}}},
		{"choosing", chosen(), []refusedMove{
			{boris, pickPicture, notYou},
			{anna, `{"type":"pick","question":6}`, "Нет такого вопроса"},
			{anna, pickSimple, "Этот вопрос уже сыгран"},
			{anna, standUp, "Во время игры можно только занять свободное место из зрителей"},
			{host, doPause, ""},
			{anna, pickPicture, "Игра на паузе"},
		}},
	}
}

const answerSent = "Ответ уже отправлен, изменить его нельзя"

func questionScenes() []scene {
	return []scene{
		{"question", chosen(move{anna, pickPicture}, move{host, doBegin}), []refusedMove{
			{anna, doBuzz, "Фальстарт! Кнопка заблокирована на секунду"},
			{host, judgeWrong, notNow},
			{host, openButtons, ""},
			{host, openButtons, notNow},
			{host, doNext, notNow},
			{boris, doBuzz, ""},
			{anna, sayAnswer, late},
			{boris, `{"type":"say","text":"Ответ","timer":1}`, late},
			{boris, `{"type":"say","text":" "}`, "Напишите ответ"},
			{boris, sayAnswer, ""},
			{boris, `{"type":"say","text":"Другой"}`, answerSent},
			{host, judgeWrong, ""},
			{boris, doBuzz, "Вы уже отвечали на этот вопрос"},
		}},
		{"loading", chosen(move{anna, pickPicture}), []refusedMove{
			{host, doNext, isLoading},
			{host, openButtons, isLoading},
			{host, `{"type":"begin","timer":1}`, started},
			{vera, doReady, started},
		}},
		{"secret", chosen(move{anna, `{"type":"pick","question":2}`}), []refusedMove{
			{boris, `{"type":"transfer","seat":2}`, notYou},
			{anna, `{"type":"transfer"}`, "Этому игроку передать нельзя"},
			{anna, `{"type":"transfer","seat":1}`, ""},
			{anna, `{"type":"secretPrice","amount":100}`, notYou},
			{boris, `{"type":"secretPrice","amount":200}`, "Выберите одну из предложенных цен"},
		}},
		{"auction", chosen(
			move{host, borisRich},
			move{host, claraRich},
			move{anna, `{"type":"pick","question":3}`},
		), []refusedMove{
			{boris, doFold, notYou},
			{anna, `{"type":"bid","kind":"none"}`, "Неизвестная ставка"},
			{anna, doFold, "Первую ставку пропустить нельзя"},
			{anna, bidAllIn, "Очков меньше номинала — ставьте номинал"},
			{anna, `{"type":"bid","kind":"raise","amount":399}`, "Ставка должна быть не меньше 400"},
			{anna, `{"type":"bid","kind":"raise","amount":401}`, "Ставка больше вашего счёта"},
			{anna, bid400, ""},
			{boris, `{"type":"bid","kind":"raise","amount":499}`, "Ставка должна быть не меньше 500"},
			{host, `{"type":"setScore","seat":1,"amount":400}`, ""},
			{boris, bidAllIn, "Недостаточно очков для ва-банка"},
			{host, borisRich, ""},
			{boris, bidAllIn, ""},
			{clara, `{"type":"bid","kind":"raise","amount":1100}`, "После ва-банка можно только пойти ва-банк или спасовать"},
		}},
		{"written answers", chosen(move{anna, pickForAll}), []refusedMove{
			{vera, `{"type":"writeAnswer","text":"Ответ"}`, notNow},
			{host, `{"type":"judgeWritten"}`, notNow},
		}},
	}
}

func finalScenes() []scene {
	return []scene{
		{"final", chosen(
			move{host, `{"type":"setScore","seat":1,"amount":200}`},
			move{host, nextRound},
			move{host, doNext},
		), []refusedMove{
			{boris, removeFirst, notYou},
			{anna, `{"type":"removeTheme","theme":3}`, "Эту тему убрать нельзя"},
			{anna, removeFirst, ""},
			{boris, removeSecond, ""},
			{anna, `{"type":"stake"}`, "Ставка должна быть от 1 до вашего счёта"},
			{anna, `{"type":"stake","amount":101}`, "Ставка должна быть от 1 до вашего счёта"},
			{clara, `{"type":"stake","amount":1}`, notNow},
			{host, doNext, ""},
			{host, doNext, ""},
			{host, `{"type":"judgeWritten","seat":0}`, ""},
			{host, `{"type":"judgeWritten","seat":1}`, ""},
			{host, doNext, ""},
			{anna, `{"type":"restart"}`, "Это может сделать только ведущий"},
			{host, doPause, notNow},
		}},
	}
}

func TestVoteRefusals(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, &httpapi.Options{})
		b.gather()
		b.people[host].leave()
		time.Sleep(16 * time.Second) // a shorter absence is not put to the vote
		synctest.Wait()
		const vote = `{"type":"voteShowman","vote":"$vote"}`
		refuse(http.StatusConflict, "Голосовать могут только игроки за столом, которые в сети").
			check(t, b.act(move{vera, vote}))
		b.play(move{anna, vote})
		refuse(http.StatusConflict, "Вы уже проголосовали").check(t, b.act(move{anna, vote}))
	})
}
