package httpapi_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"svoyak/internal/httpapi"
)

// A pinned save is a file from testdata/saves. Its first line is a saved game
// exactly as the server of January 2027 wrote it, but for the IDs and tokens.
// The rest is what this server then showed to each of everybody() after a
// restart. Never write these files anew to make a test pass: they stand for
// the games people have on their disks.

const (
	savedRoom   = "0123456789abcdef0123456789abcdef"
	savesFolder = "testdata/saves"
	restarted   = "Сервер перезапустили. Игра на паузе — ведущий продолжит её, когда все вернутся"
)

// savedToken is the token of a person in the pinned saves.
func savedToken(name string) string {
	return map[string]string{
		host: "token-of-host", anna: "token-of-anna", boris: "token-of-boris", clara: "token-of-clara", vera: "token-of-vera",
	}[name]
}

// stage is a moment at which a game was saved.
type stage struct {
	file, phase string
	made        []move // how the game got there
	left        string // who then left and lost the place
	next        []move // what moves the restored game on
	wait        time.Duration
	then        string // the phase it comes to
}

func (s *stage) paused() bool { return s.phase != inLobby && s.phase != "gameOver" }

// then is a game played on from where it was.
func then(before []move, more ...move) []move { return append(slices.Clip(before), more...) }

func stages() []stage { return slices.Concat(tableStages(), questionStages(), finalStages()) }

func judgeWritten(seat string) move {
	return move{host, `{"type":"judgeWritten","correct":true,"seat":` + seat + `}`}
}

// tableStages are between questions and before a question is read.
func tableStages() []stage {
	secret := chosen(move{anna, `{"type":"pick","question":2}`})
	transfer := move{anna, `{"type":"transfer","seat":1}`}
	return []stage{
		{file: "lobby", phase: inLobby, next: []move{{host, doStart}}, then: "roundIntro"},
		{
			file: "round-intro", phase: "roundIntro", made: []move{{host, doStart}, {host, addTime}},
			wait: 14 * time.Second, then: inChoose,
		},
		{file: "choose", phase: inChoose, made: chosen(), next: []move{{anna, pickPicture}}, then: inQuestion},
		{
			file: "choose-no-showman", phase: inChoose, made: chosen(), left: host,
			next: []move{{host, pickPicture}}, then: inQuestion,
		},
		{file: "secret-transfer", phase: "secretTransfer", made: secret, next: []move{transfer}, then: inSecret},
		{
			file: "secret-price", phase: inSecret, made: then(secret, transfer),
			next: []move{{boris, `{"type":"secretPrice","amount":500}`}}, then: inQuestion,
		},
		{
			file: "auction", phase: inAuction,
			made: chosen(
				move{host, borisRich}, move{host, claraRich}, move{anna, `{"type":"pick","question":3}`},
				move{anna, bid400}, move{boris, bidAllIn},
			),
			next: []move{{clara, doFold}}, then: inQuestion,
		},
	}
}

func questionStages() []stage {
	picture := chosen(move{anna, pickPicture})
	forAll := chosen(move{anna, pickForAll}, move{anna, `{"type":"writeAnswer","text":"Все"}`})
	return []stage{
		{
			file: "question-loading", phase: inQuestion, made: then(picture, move{boris, doReady}),
			next: []move{{host, doBegin}}, wait: 9 * time.Second, then: inAnswer,
		},
		{ // Boris has pressed the button too early and is blocked for a second
			file: "question-reading", phase: inQuestion,
			made: []move{{host, doStart}, {host, doNext}, {host, pickSimple}, {boris, doBuzz}},
			wait: 8 * time.Second, then: inAnswer,
		},
		{ // Clara was wrong and then lost the seat
			file: "question-buttons", phase: inQuestion,
			made: then(
				picture, move{host, doBegin}, move{host, openButtons}, move{clara, doBuzz}, move{host, judgeWrong},
				move{vera, `{"type":"chat","text":"Ой"}`}, move{host, freeClara},
			),
			next: []move{{boris, doBuzz}, {host, judgeRight}}, then: inAnswer,
		},
		{ // without risk, and the answer waits for the showman
			file: "question-answered", phase: inQuestion,
			made: chosen(
				move{anna, `{"type":"pick","question":5}`}, move{host, openButtons}, move{anna, `{"type":"say","text":"Даром"}`},
			),
			next: []move{{host, judgeWrong}}, then: inAnswer,
		},
		{file: "written", phase: inWritten, made: forAll, wait: 33 * time.Second, then: inJudging},
		{
			file: "written-judge", phase: inJudging, made: then(forAll, move{host, doNext}, judgeWritten("0")),
			next: []move{judgeWritten("1"), judgeWritten("2")}, then: inAnswer,
		},
		{
			file: "answer", phase: inAnswer, made: then(picture, move{host, doBegin}, move{host, `{"type":"skip"}`}),
			wait: 5 * time.Second, then: inChoose,
		},
	}
}

func finalStages() []stage {
	final := chosen(
		move{host, `{"type":"setScore","seat":1,"amount":200}`}, move{host, `{"type":"setScore","seat":2,"amount":300}`},
		move{host, nextRound}, move{host, doNext}, move{anna, removeFirst},
	)
	stakes := then(final, move{boris, removeSecond}, move{anna, `{"type":"stake","amount":50}`})
	written := then(stakes, move{host, doNext}, move{boris, `{"type":"writeAnswer","text":"3"}`})
	return []stage{
		{file: "final-remove", phase: "finalRemove", made: final, next: []move{{boris, removeSecond}}, then: "finalStake"},
		{file: "final-stake", phase: "finalStake", made: stakes, wait: 30 * time.Second, then: inWritten},
		{file: "final-written", phase: inWritten, made: written, wait: 48 * time.Second, then: inJudging},
		{ // Clara has left before the end
			file: "game-over", phase: "gameOver",
			made: then(
				written, move{host, doNext}, judgeWritten("0"), judgeWritten("1"), move{host, freeClara}, move{host, doNext},
			),
			next: []move{{host, `{"type":"restart"}`}}, then: inLobby,
		},
	}
}

// eachStage runs the test for the file of every stage, in a bubble.
func eachStage(t *testing.T, test func(t *testing.T, s *stage, file string)) {
	t.Helper()
	for _, s := range stages() {
		t.Run(s.file, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { test(t, &s, filepath.Join(savesFolder, s.file+".txt")) })
		})
	}
}

func pinnedLines(t *testing.T, file string) (saved string, views []string) {
	t.Helper()
	data, err := os.ReadFile(file) //nolint:gosec // G304: имена файлов перечислены в stages
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	return lines[0], lines[1:]
}

// restore starts a server that finds the saved game.
func restore(t *testing.T, saved string) *bench {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, savedRoom+".json"), []byte(saved))
	b := newBench(t, &httpapi.Options{SaveDir: dir})
	b.room = apiRooms + "/" + savedRoom
	for _, name := range everybody() {
		b.people[name] = &person{token: savedToken(name)}
	}
	return b
}

// lookAround opens and closes the page of everybody in turn and returns what
// each of them saw. The showman is the last: a place lost waits for them.
func (b *bench) lookAround() []string {
	b.t.Helper()
	members := slices.Concat(everybody()[1:], []string{host})
	seen := make([]string, 0, len(members))
	for _, name := range members {
		b.enter(name)
		seen = append(seen, strings.TrimSpace(*b.people[name].state.Load()))
		b.people[name].leave()
	}
	return seen
}

func TestPinnedSavesLookTheSame(t *testing.T) {
	t.Parallel()
	eachStage(t, func(t *testing.T, s *stage, file string) {
		t.Helper()
		saved, want := pinnedLines(t, file)
		b := restore(t, saved)
		for i, got := range b.lookAround() {
			if got != want[i] {
				t.Errorf("member %d sees\n%s\nwant\n%s", i, got, want[i])
			}
		}
		for _, name := range everybody() {
			b.enter(name)
		}
		if got := b.view(host).Phase; got != s.phase {
			t.Errorf("phase %s, want %s", got, s.phase)
		}
		if s.paused() {
			b.play(move{host, `{"type":"resume"}`})
		}
		b.play(s.next...)
		time.Sleep(s.wait)
		synctest.Wait()
		if got := b.view(host).Phase; got != s.then {
			t.Errorf("the game went on to %s, want %s", got, s.then)
		}
	})
}

// TestPinnedSavesAreKept: a restart writes the same save again, except for the
// line in the feed that tells about the restart.
func TestPinnedSavesAreKept(t *testing.T) {
	t.Parallel()
	parse := func(t *testing.T, data string) (whole, room map[string]any) {
		t.Helper()
		if err := json.Unmarshal([]byte(data), &whole); err != nil {
			t.Fatal(err)
		}
		room, ok := whole["room"].(map[string]any)
		if !ok {
			t.Fatal("no room in the save")
		}
		delete(whole, "room")
		return whole, room
	}
	eachStage(t, func(t *testing.T, s *stage, file string) {
		t.Helper()
		saved, _ := pinnedLines(t, file)
		b := restore(t, saved)
		b.stop()
		wantFile, wantRoom := parse(t, saved)
		gotFile, gotRoom := parse(t, b.savedGame())
		if feed, ok := gotRoom["feed"].([]any); ok && s.paused() {
			last, ok := feed[len(feed)-1].(map[string]any)
			if !ok || last["text"] != restarted {
				t.Errorf("the last line of the feed is %v", last)
			}
			gotRoom["feed"] = feed[:len(feed)-1]
		}
		if !reflect.DeepEqual(gotFile, wantFile) || !reflect.DeepEqual(gotRoom, wantRoom) {
			t.Errorf("saved again\n%v\n%v, want\n%v\n%v", gotFile, gotRoom, wantFile, wantRoom)
		}
	})
}

// TestSaveWithoutShowmanFields: saves written before SAN-60 have no "former"
// (who the free showman's place belongs to). before-former.txt is such a save.
// The showman had left that game, so it has no "showman" either. The game still
// goes on after a restore, once the showman takes the place again.
func TestSaveWithoutShowmanFields(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		saved, want := pinnedLines(t, filepath.Join(savesFolder, "before-former.txt"))
		if strings.Contains(saved, `"former"`) || strings.Contains(saved, `"showman":`) {
			t.Fatal("the save has the fields it is here to lack")
		}
		b := restore(t, saved)
		if got := b.lookAround(); !slices.Equal(got, want) {
			t.Errorf("members see\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		for _, name := range everybody() {
			b.enter(name)
		}
		b.play(move{host, `{"type":"seat","role":"showman"}`}, move{host, `{"type":"resume"}`}, move{host, pickPicture})
		if got := b.view(host).Phase; got != inQuestion {
			t.Errorf("the game went on to %s, want %s", got, inQuestion)
		}
	})
}

// savedGame returns the only save there is.
func (b *bench) savedGame() string {
	b.t.Helper()
	files, err := filepath.Glob(filepath.Join(b.opt.SaveDir, "*.json"))
	if err != nil || len(files) != 1 {
		b.t.Fatalf("saves: %v, %v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

// TestWritePinnedSaves makes the files of new stages. It does not touch those
// there are. PIN_SAVES=1 go test ./internal/httpapi -run TestWritePinnedSaves.
func TestWritePinnedSaves(t *testing.T) {
	t.Parallel()
	if os.Getenv("PIN_SAVES") == "" {
		t.Skip("новые сохранения пишутся только с PIN_SAVES=1")
	}
	for _, s := range stages() {
		file := filepath.Join(savesFolder, s.file+".txt")
		if _, err := os.Stat(file); err == nil {
			continue
		}
		t.Run(s.file, func(t *testing.T) {
			t.Parallel()
			var lines []string
			synctest.Test(t, func(t *testing.T) { lines = append(lines, makeSave(t, &s)) })
			synctest.Test(t, func(t *testing.T) { lines = append(lines, restore(t, lines[0]).lookAround()...) })
			writeFile(t, file, []byte(strings.Join(lines, "\n")+"\n"))
		})
	}
}

// makeSave plays up to the stage, stops the server and returns what it saved.
func makeSave(t *testing.T, s *stage) string {
	t.Helper()
	b := newBench(t, &httpapi.Options{SaveDir: t.TempDir()})
	b.gather()
	for _, m := range s.made {
		b.act(m) // a false start is refused
	}
	if s.left != "" {
		b.people[s.left].leave()
		time.Sleep(6 * time.Minute)
		synctest.Wait()
	}
	if got := b.view(anna).Phase; got != s.phase {
		t.Fatalf("phase %s, want %s", got, s.phase)
	}
	b.stop()
	return withoutSecrets(t, b.savedGame())
}

// withoutSecrets puts made-up IDs and tokens in place of the random ones.
func withoutSecrets(t *testing.T, saved string) string {
	t.Helper()
	type client struct {
		ID    string `json:"id"`
		Token string `json:"token"`
		Name  string `json:"name"`
	}
	type room struct {
		ID       string   `json:"id"`
		MediaKey string   `json:"mediaKey"`
		Clients  []client `json:"clients"`
	}
	var file struct {
		Room room `json:"room"`
	}
	if err := json.Unmarshal([]byte(saved), &file); err != nil {
		t.Fatal(err)
	}
	swap := make([]string, 0, 4+4*len(file.Room.Clients))
	swap = append(swap, file.Room.ID, savedRoom, file.Room.MediaKey, "media-key")
	for i, c := range file.Room.Clients { // sorted by ID, and stay so
		swap = append(swap, c.ID, "client-"+string(rune('1'+i)), c.Token, savedToken(c.Name))
	}
	return strings.NewReplacer(swap...).Replace(saved)
}
