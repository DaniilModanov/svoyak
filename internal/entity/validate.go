package entity

import (
	"fmt"
	"strings"
)

// maxProblems caps how many problems Validate reports in one error.
const maxProblems = 5

// ValidationError lists, in Russian, why a package cannot be played.
type ValidationError string

func (e ValidationError) Error() string { return "пакет некорректен:\n" + string(e) }

func knownQuestionType(kind string) bool {
	switch kind {
	case QSimple, QSecret, QSecretPublicPrice, QSecretNoQuestion,
		QStake, QStakeAll, QNoRisk, QForAll, QForYourself:
		return true
	default:
		return false
	}
}

// Validate checks that the package can be played: it has rounds, every round
// and theme has questions, every question has content and a right answer,
// and question types are known. An inverted or negative numberSet is not an
// error: real packages contain them, so the game must cope with them. The error lists
// the first problems found, in Russian, ready to show to the user.
func (p *Package) Validate() error {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	if len(p.Rounds) == 0 {
		add("в пакете нет раундов")
	}
	for ri := range p.Rounds {
		rd := &p.Rounds[ri]
		rname := fmt.Sprintf("раунд %d «%s»", ri+1, rd.Name)
		switch rd.Type {
		case "", RoundStandard, RoundStandardEnglish, RoundFinal:
		default:
			add("%s: неизвестный тип раунда %q", rname, rd.Type)
		}
		if len(rd.Themes) == 0 {
			if rd.IsFinal() {
				add("%s: в финальном раунде нет тем", rname)
			} else {
				add("%s: нет тем", rname)
			}
		}
		for ti := range rd.Themes {
			t := &rd.Themes[ti]
			tname := fmt.Sprintf("%s, тема «%s»", rname, t.Name)
			if len(t.Questions) == 0 {
				add("%s: нет вопросов", tname)
			}
			for qi := range t.Questions {
				validateQuestion(&t.Questions[qi], fmt.Sprintf("%s, вопрос %d", tname, qi+1), add)
			}
		}
	}

	if len(problems) == 0 {
		return nil
	}
	more := ""
	if len(problems) > maxProblems {
		more = fmt.Sprintf("\n…и ещё %d", len(problems)-maxProblems)
		problems = problems[:maxProblems]
	}
	return ValidationError(strings.Join(problems, "\n") + more)
}

func validateQuestion(q *Question, name string, add func(string, ...any)) {
	kind := q.Kind()
	if !knownQuestionType(kind) {
		add("%s: неизвестный тип вопроса %q", name, q.Type)
		return
	}
	if kind != QSecretNoQuestion {
		if len(q.Body()) == 0 {
			add("%s: нет текста вопроса", name)
		}
		if len(q.Right) == 0 {
			add("%s: нет правильного ответа", name)
		}
	}
}
