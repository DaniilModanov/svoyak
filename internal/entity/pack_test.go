package entity

import (
	"slices"
	"testing"
	"time"
)

func TestNormalize(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, want NumberSet }{
		{NumberSet{Minimum: 100, Maximum: 500, Step: 100}, NumberSet{Minimum: 100, Maximum: 500, Step: 100}},
		{NumberSet{Minimum: 500, Maximum: 100, Step: 100}, NumberSet{Minimum: 100, Maximum: 500, Step: 100}},
		{NumberSet{Minimum: 100, Maximum: 500, Step: -1}, NumberSet{Minimum: 100, Maximum: 500}},
	} {
		p, ns := validPackage(), c.in
		q := &p.Rounds[1].Themes[0].Questions[0]
		q.Params = append(q.Params, Param{Name: "price", NumberSet: &ns})
		p.Normalize()
		if ns != c.want {
			t.Errorf("%+v became %+v, want %+v", c.in, ns, c.want)
		}
	}
}

func TestLogoPath(t *testing.T) {
	t.Parallel()
	for logo, want := range map[string]string{"": "", "@кот.png": "Images/кот.png", "https://example.com/a.png": ""} {
		if got := (&Package{Logo: logo}).LogoPath(); got != want {
			t.Errorf("logo %q: path %q, want %q", logo, got, want)
		}
	}
}

// TestWalk: every item is visited in the order of the package, together with
// the round, theme and question it belongs to.
func TestWalk(t *testing.T) {
	t.Parallel()
	p := validPackage()
	q := &p.Rounds[0].Themes[0].Questions[0]
	q.Params = append(q.Params, Param{Name: "answer", Items: []Item{{Value: "Башня"}, {Value: "Вот она"}}})
	var got []string
	p.Walk(func(r *Round, th *Theme, q *Question, it *Item) {
		if q != &th.Questions[0] {
			t.Errorf("%q: not the question of the theme", it.Value)
		}
		got = append(got, r.Name+"/"+th.Name+"/"+it.Value)
	})
	want := []string{
		"Первый/Города/Столица Франции?", "Первый/Города/Башня", "Первый/Города/Вот она", "Финал/Реки/Столица Франции?",
	}
	if !slices.Equal(got, want) {
		t.Errorf("visited %q, want %q", got, want)
	}
}

func TestQuestionContent(t *testing.T) {
	t.Parallel()
	var empty Question
	if empty.Kind() != QSimple || empty.Body() != nil || empty.AnswerContent() != nil || empty.Param("price") != nil {
		t.Errorf("empty question: kind %q, body %v, answer %v", empty.Kind(), empty.Body(), empty.AnswerContent())
	}
	q := validQuestion()
	q.Type = QStake
	q.Params = append(q.Params, Param{Name: "answer", Items: []Item{{Value: "Она"}}})
	if q.Kind() != QStake {
		t.Errorf("kind %q, want %q", q.Kind(), QStake)
	}
	if body := q.Body(); len(body) != 1 || body[0].Value != "Столица Франции?" {
		t.Errorf("body %v", body)
	}
	if answer := q.AnswerContent(); len(answer) != 1 || answer[0].Value != "Она" {
		t.Errorf("answer %v", answer)
	}
}

func TestItemDur(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]time.Duration{
		"": 0, "скоро": 0, "00:05": 0, "00:00:05": 5 * time.Second, "01:02:03": time.Hour + 2*time.Minute + 3*time.Second,
	} {
		if got := (Item{Duration: in}).Dur(); got != want {
			t.Errorf("duration %q: %v, want %v", in, got, want)
		}
	}
}

func TestItemMediaPath(t *testing.T) {
	t.Parallel()
	for kind, want := range map[string]string{
		ItemImage: "Images/a b", ItemAudio: "Audio/a b", ItemVideo: "Video/a b", ItemHTML: "Html/a b",
		"": "/a b", // a reference from a text has no folder, so no file is found
	} {
		it := Item{Type: kind, IsRef: true, Value: " a b\n"}
		if got := it.MediaPath(); got != want {
			t.Errorf("type %q: path %q, want %q", kind, got, want)
		}
		it.IsRef = false
		if got := it.MediaPath(); got != "" {
			t.Errorf("type %q, not a reference: path %q", kind, got)
		}
	}
}
