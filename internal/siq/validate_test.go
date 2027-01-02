package siq

import (
	"path/filepath"
	"strings"
	"testing"
)

func validQuestion() Question {
	return Question{
		Price:  100,
		Params: []Param{{Name: "question", Items: []Item{{Value: "Столица Франции?"}}}},
		Right:  []string{"Париж"},
	}
}

func validPackage() *Package {
	return &Package{Rounds: []Round{
		{Name: "Первый", Themes: []Theme{{Name: "Города", Questions: []Question{validQuestion()}}}},
		{Name: "Финал", Type: RoundFinal, Themes: []Theme{{Name: "Реки", Questions: []Question{validQuestion()}}}},
	}}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		mutate  func(p *Package)
		wantErr string // "" — пакет корректен
	}{
		{"valid", func(*Package) {}, ""},
		{"round type standart (SIGame spelling)", func(p *Package) { p.Rounds[0].Type = "standart" }, ""},
		{"round type standard (English spelling)", func(p *Package) { p.Rounds[0].Type = "standard" }, ""},
		{"no rounds", func(p *Package) { p.Rounds = nil }, "нет раундов"},
		{"round without themes", func(p *Package) { p.Rounds[0].Themes = nil }, "раунд 1 «Первый»: нет тем"},
		{"final without themes", func(p *Package) { p.Rounds[1].Themes = nil }, "в финальном раунде нет тем"},
		{"theme without questions", func(p *Package) {
			p.Rounds[1].Themes[0].Questions = nil
		}, "тема «Реки»: нет вопросов"},
		{"unknown round type", func(p *Package) { p.Rounds[0].Type = "blitz" }, `неизвестный тип раунда "blitz"`},
		{"unknown question type", func(p *Package) {
			p.Rounds[0].Themes[0].Questions[0].Type = "cat"
		}, `неизвестный тип вопроса "cat"`},
		{"no body", func(p *Package) { p.Rounds[0].Themes[0].Questions[0].Params = nil }, "вопрос 1: нет текста вопроса"},
		{"no right answer", func(p *Package) { p.Rounds[0].Themes[0].Questions[0].Right = nil }, "нет правильного ответа"},
		{"secretNoQuestion needs no body", func(p *Package) {
			q := &p.Rounds[0].Themes[0].Questions[0]
			q.Type, q.Params, q.Right = QSecretNoQuestion, nil, nil
		}, ""},
		{"inverted numberSet is tolerated", func(p *Package) {
			q := &p.Rounds[0].Themes[0].Questions[0]
			q.Type = QSecret
			q.Params = append(q.Params, Param{
				Name: "price", Type: "numberSet",
				NumberSet: &NumberSet{Minimum: 300, Maximum: 100, Step: -1},
			})
		}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := validPackage()
			tt.mutate(p)
			err := p.Validate()
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tt.wantErr != "" && err == nil:
				t.Errorf("want error containing %q, got nil", tt.wantErr)
			case tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr):
				t.Errorf("error %q does not contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateCapsProblems(t *testing.T) {
	t.Parallel()
	p := validPackage()
	for range 10 {
		p.Rounds = append(p.Rounds, Round{Name: "пустой"})
	}
	err := p.Validate()
	if err == nil || !strings.Contains(err.Error(), "…и ещё 5") {
		t.Fatalf("want capped error, got %v", err)
	}
}

func TestValidateExamplePackages(t *testing.T) {
	t.Parallel()
	for _, f := range examplePacks(t) {
		a, err := Open(f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if err := a.Package.Validate(); err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
		}
		if err := a.Close(); err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
		}
	}
}

// TestValidateStandartFromXML parses round types as SIGame writes them.
func TestValidateStandartFromXML(t *testing.T) {
	t.Parallel()
	const xml = `<?xml version="1.0" encoding="utf-8"?>
<package name="p" version="5"><rounds>
  <round name="Первый" type="standart"><themes><theme name="t"><questions>
    <question price="100"><params><param name="question" type="content"><item>?</item></param></params>
    <right><answer>!</answer></right></question>
  </questions></theme></themes></round>
  <round name="Финал" type="final"><themes><theme name="f"><questions>
    <question price="0"><params><param name="question" type="content"><item>?</item></param></params>
    <right><answer>!</answer></right></question>
  </questions></theme></themes></round>
</rounds></package>`
	p, err := Parse(strings.NewReader(xml))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("SIGame package with type=standart rejected: %v", err)
	}
	if p.Rounds[0].IsFinal() || !p.Rounds[1].IsFinal() {
		t.Errorf("IsFinal = %v, %v; want false, true", p.Rounds[0].IsFinal(), p.Rounds[1].IsFinal())
	}
}
