package game

import (
	"archive/zip"
	"bytes"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"svoyak/internal/entity"
	"svoyak/internal/siq"
)

// Run longer locally with:
//
//	go test ./internal/usecase/game -run '^$' -fuzz FuzzRoom -fuzztime 1m

func exampleContentXML(tb testing.TB) [][]byte {
	tb.Helper()
	files, err := filepath.Glob("../../../game_examples/*.siq")
	if err != nil {
		tb.Fatal(err)
	}
	out := make([][]byte, 0, len(files))
	for _, f := range files {
		zr, err := zip.OpenReader(f)
		if err != nil {
			tb.Fatalf("%s: %v", f, err)
		}
		data, err := fs.ReadFile(zr, "content.xml")
		err = errors.Join(err, zr.Close())
		if err != nil {
			tb.Fatalf("%s: %v", f, err)
		}
		out = append(out, data)
	}
	return out
}

// seedXML covers a plain, a secret and an auction question, and a final.
const seedXML = `<package name="p"><rounds><round name="r"><themes><theme name="t"><questions>
<question price="100"><params><param name="question"><item>?</item></param></params>
<right><answer>!</answer></right></question>
<question price="300" type="secret"><params><param name="question"><item>?</item></param>
<param name="price" type="numberSet"><numberSet minimum="500" maximum="100" step="100"/></param></params>
<right><answer>!</answer></right></question>
<question price="200" type="stake"><params><param name="question"><item type="image" isRef="True">x.png</item></param>
</params><right><answer>!</answer></right></question>
</questions></theme></themes></round>
<round name="f" type="final"><themes><theme name="a"><questions>
<question price="0"><params><param name="question"><item>?</item></param></params>
<right><answer>!</answer></right></question>
</questions></theme></themes></round></rounds></package>`

// FuzzRoom builds a room from an arbitrary content.xml that passes
// validation (as the server would accept it) and plays it up to the first
// question of every round, rendering views for all participants. A secret
// question is also transferred and priced, which runs numberOptions.
func FuzzRoom(f *testing.F) {
	f.Add([]byte(seedXML))
	for _, c := range exampleContentXML(f) {
		f.Add(c)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		t.Parallel()
		pkg, err := siq.Parse(bytes.NewReader(data))
		if err != nil || pkg.Validate() != nil {
			return
		}
		// Timers must not fire during an iteration: the showman drives the game.
		r := NewRoom("fuzz", "", &Pack{ID: "fuzz", Archive: &siq.Archive{Package: pkg}}, 3, frozenConfig())
		defer r.Close()

		g := &fuzzGame{t: t, r: r, host: join(t, r, "Ведущий", entity.RoleShowman)}
		g.clients = []*Client{g.host, join(t, r, "Аня", entity.RolePlayer), join(t, r, "Боря", entity.RolePlayer)}
		if err := r.Do(g.host, entity.Action{Type: entity.ActionStart}); err != nil {
			t.Fatalf("start: %v", err)
		}
		for range len(pkg.Rounds) + 1 {
			if !g.playRound() {
				return
			}
		}
	})
}

// fuzzGame is a room driven by the showman.
type fuzzGame struct {
	t       *testing.T
	r       *Room
	host    *Client
	clients []*Client
}

// views renders the state for everyone; it only must not panic.
func (g *fuzzGame) views() {
	for _, c := range g.clients {
		g.r.View(c)
	}
}

// try performs an action the rules may refuse and reports whether they did not.
func (g *fuzzGame) try(a entity.Action) bool {
	g.t.Helper()
	if err := g.r.Do(g.host, a); err != nil {
		g.t.Logf("%s refused: %v", a.Type, err)
		return false
	}
	return true
}

// playRound plays one question of the round and moves on to the next round.
// It reports false when the game is over.
func (g *fuzzGame) playRound() bool {
	g.views()
	g.try(entity.Action{Type: entity.ActionNext}) // round intro → choose (or final)
	g.views()
	g.r.mu.Lock()
	phase, rd := g.r.phase, g.r.round()
	g.r.mu.Unlock()
	if phase == entity.PhaseGameOver {
		return false
	}
	if phase == entity.PhaseChoose && rd != nil {
		// Pick a question still on the board, secret ones first so
		// that transfer and numberOptions get exercised.
		for _, k := range pickOrder(rd) {
			if g.try(entity.Action{Type: entity.ActionPick, Theme: k[0], Question: k[1]}) {
				break
			}
		}
		g.views()
		g.playSecret()
		g.views()
	}
	return g.try(entity.Action{Type: entity.ActionNextRound})
}

// playSecret, if a secret question is on, transfers it to the first candidate
// and picks the first offered price, as the showman may do.
func (g *fuzzGame) playSecret() {
	r := g.r
	r.mu.Lock()
	phase, sec := r.phase, r.sec
	to := -1
	if sec != nil && len(sec.candidates) > 0 {
		to = sec.candidates[0]
	}
	r.mu.Unlock()
	if phase == entity.PhaseSecretTransfer && to >= 0 {
		g.try(entity.Action{Type: entity.ActionTransfer, Seat: to})
	}

	r.mu.Lock()
	phase, sec = r.phase, r.sec
	price, ok := 0, false
	if sec != nil && len(sec.options) > 0 {
		price, ok = sec.options[0], true
	}
	r.mu.Unlock()
	if phase == entity.PhaseSecretPrice && ok {
		g.try(entity.Action{Type: entity.ActionSecretPrice, Amount: price})
	}
}

// pickOrder lists the round's questions as {theme, question}, secret first.
func pickOrder(rd *entity.Round) [][2]int {
	var secret, rest [][2]int
	for ti := range rd.Themes {
		for qi, q := range rd.Themes[ti].Questions {
			switch q.Kind() {
			case entity.QSecret, entity.QSecretPublicPrice, entity.QSecretNoQuestion:
				secret = append(secret, [2]int{ti, qi})
			default:
				rest = append(rest, [2]int{ti, qi})
			}
		}
	}
	return append(secret, rest...)
}
