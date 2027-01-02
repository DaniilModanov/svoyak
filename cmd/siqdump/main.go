// siqdump prints the structure of a .siq package.
//
//	go run ./cmd/siqdump game_examples/pack.siq
//	go run ./cmd/siqdump -json game_examples/pack.siq > pack.json
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"svoyak/internal/entity"
	"svoyak/internal/siq"
)

const (
	exitUsage   = 2
	maxItemText = 60 // characters of an item shown in the listing
)

func main() {
	asJSON := flag.Bool("json", false, "print the parsed package as JSON")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: siqdump [-json] file.siq")
		os.Exit(exitUsage)
	}
	render := describe
	if *asJSON {
		render = marshal
	}
	if err := dump(os.Stdout, flag.Arg(0), render); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func dump(w io.Writer, path string, render func(*siq.Archive) (string, error)) error {
	a, err := siq.Open(path)
	if err != nil {
		return fmt.Errorf("siqdump: %w", err)
	}
	out, err := render(a)
	err = errors.Join(err, a.Close())
	if err != nil {
		return err
	}
	if _, err = io.WriteString(w, out); err != nil {
		return fmt.Errorf("siqdump: %w", err)
	}
	return nil
}

func marshal(a *siq.Archive) (string, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(a.Package); err != nil {
		return "", fmt.Errorf("siqdump: %w", err)
	}
	return b.String(), nil
}

func describe(a *siq.Archive) (string, error) {
	var b strings.Builder
	p := a.Package
	fmt.Fprintf(&b, "Пакет: %s (v%s, %s, сложность %d)\n", p.Name, p.Version, p.Date, p.Difficulty)
	fmt.Fprintf(&b, "Авторы: %s | Логотип: %s\n", strings.Join(p.Info.Authors, ", "), p.LogoPath())
	fmt.Fprintf(&b, "Теги: %s\n", strings.Join(p.Tags, ", "))

	questions := 0
	for i := range p.Rounds {
		questions += describeRound(&b, &p.Rounds[i])
	}

	fmt.Fprintf(&b, "\nИтого: раундов %d, вопросов %d, файлов в манифесте %d\n", len(p.Rounds), questions, len(p.Files))
	missing := a.MissingMedia()
	if len(missing) == 0 {
		b.WriteString("Все медиа-ссылки найдены в архиве.\n")
		return b.String(), nil
	}
	fmt.Fprintf(&b, "Не найдено в архиве (%d):\n", len(missing))
	for _, path := range missing {
		fmt.Fprintf(&b, "   %s\n", path)
	}
	return b.String(), nil
}

// describeRound lists the round's questions and returns how many there are.
func describeRound(b *strings.Builder, r *entity.Round) int {
	kind := "обычный"
	if r.IsFinal() {
		kind = "финал"
	}
	fmt.Fprintf(b, "\n=== Раунд %q (%s), тем: %d\n", r.Name, kind, len(r.Themes))
	questions := 0
	for _, t := range r.Themes {
		fmt.Fprintf(b, "  ── %s", t.Name)
		if t.Info.Comments != "" {
			fmt.Fprintf(b, "  [%s]", t.Info.Comments)
		}
		b.WriteByte('\n')
		for _, q := range t.Questions {
			fmt.Fprintf(b, "     %5d%s %s → %s\n", q.Price, typeLabel(q), bodyText(q), strings.Join(q.Right, " / "))
		}
		questions += len(t.Questions)
	}
	return questions
}

// typeLabel describes a special question, e.g. " <secret 100..500/100>".
func typeLabel(q entity.Question) string {
	if q.Kind() == entity.QSimple {
		return ""
	}
	price := ""
	if p := q.Param("price"); p != nil && p.NumberSet != nil {
		price = fmt.Sprintf(" %d..%d/%d", p.NumberSet.Minimum, p.NumberSet.Maximum, p.NumberSet.Step)
	}
	return " <" + q.Kind() + price + ">"
}

func bodyText(q entity.Question) string {
	body := q.Body()
	parts := make([]string, 0, len(body))
	for _, it := range body {
		if it.IsRef {
			parts = append(parts, "["+it.Kind()+": "+it.Value+"]")
		} else {
			parts = append(parts, short(it.Value, maxItemText))
		}
	}
	return strings.Join(parts, " ")
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
