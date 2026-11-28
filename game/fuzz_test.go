package game

import (
	"archive/zip"
	"bytes"
	"io"
	"path/filepath"
	"testing"
	"time"

	"svoyak/siq"
)

// Run longer locally with:
//
//	go test ./game -run '^$' -fuzz FuzzRoom -fuzztime 1m

func exampleContentXML(tb testing.TB) [][]byte {
	tb.Helper()
	files, _ := filepath.Glob("../game_examples/*.siq")
	var out [][]byte
	for _, f := range files {
		zr, err := zip.OpenReader(f)
		if err != nil {
			tb.Fatalf("%s: %v", f, err)
		}
		for _, zf := range zr.File {
			if zf.Name != "content.xml" {
				continue
			}
			rc, err := zf.Open()
			if err != nil {
				tb.Fatal(err)
			}
			data, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				tb.Fatal(err)
			}
			out = append(out, data)
		}
		zr.Close()
	}
	return out
}

// FuzzRoom builds a room from an arbitrary content.xml that passes
// validation (as the server would accept it) and plays it up to the first
// question of every round, rendering views for all participants.
func FuzzRoom(f *testing.F) {
	f.Add([]byte(`<package name="p"><rounds><round name="r"><themes><theme name="t"><questions>
<question price="100"><params><param name="question"><item>?</item></param></params><right><answer>!</answer></right></question>
<question price="200" type="stake"><params><param name="question"><item type="image" isRef="True">x.png</item></param></params><right><answer>!</answer></right></question>
</questions></theme></themes></round>
<round name="f" type="final"><themes><theme name="a"><questions>
<question price="0"><params><param name="question"><item>?</item></param></params><right><answer>!</answer></right></question>
</questions></theme></themes></round></rounds></package>`))
	for _, c := range exampleContentXML(f) {
		f.Add(c)
	}
	cfg := DefaultConfig()
	for _, d := range []*time.Duration{&cfg.IntroTime, &cfg.ButtonTime, &cfg.AnswerTime, &cfg.AnswerShowTime,
		&cfg.WrittenTime, &cfg.FinalStakeTime, &cfg.FinalTime} {
		*d = time.Hour // timers must not fire during an iteration; the showman drives the game
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		pkg, err := siq.Parse(bytes.NewReader(data))
		if err != nil || pkg.Validate() != nil {
			return
		}
		r := NewRoom("fuzz", "", &Pack{ID: "fuzz", Archive: &siq.Archive{Package: pkg}}, 3, cfg)
		defer r.Close()

		host, err := r.Join("Ведущий", RoleShowman, "")
		if err != nil {
			t.Fatal(err)
		}
		clients := []*Client{host}
		for _, name := range []string{"Аня", "Боря"} {
			c, err := r.Join(name, RolePlayer, "")
			if err != nil {
				t.Fatal(err)
			}
			clients = append(clients, c)
		}
		views := func() {
			for _, c := range clients {
				_ = r.View(c)
			}
		}
		if err := r.Do(host, Action{Type: "start"}); err != nil {
			t.Fatalf("start: %v", err)
		}
		for round := 0; round < len(pkg.Rounds)+1; round++ {
			views()
			_ = r.Do(host, Action{Type: "next"}) // round intro → choose (or final)
			views()
			r.mu.Lock()
			phase, rd := r.phase, r.round()
			r.mu.Unlock()
			if phase == PhaseGameOver {
				return
			}
			if phase == PhaseChoose && rd != nil {
				// Pick the first question that is still on the board.
				picked := false
				for ti := range rd.Themes {
					for qi := range rd.Themes[ti].Questions {
						if r.Do(host, Action{Type: "pick", Theme: ti, Question: qi}) == nil {
							picked = true
							break
						}
					}
					if picked {
						break
					}
				}
				views()
			}
			if err := r.Do(host, Action{Type: "nextRound"}); err != nil {
				return
			}
		}
	})
}
