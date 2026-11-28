// siqdump prints the structure of a .siq package.
//
//	go run ./cmd/siqdump game_examples/pack.siq
//	go run ./cmd/siqdump -json game_examples/pack.siq > pack.json
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"svoyak/siq"
)

func main() {
	asJSON := flag.Bool("json", false, "print the parsed package as JSON")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: siqdump [-json] file.siq")
		os.Exit(2)
	}
	a, err := siq.Open(flag.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer a.Close()
	p := a.Package

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(p); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	fmt.Printf("Пакет: %s (v%s, %s, сложность %d)\n", p.Name, p.Version, p.Date, p.Difficulty)
	fmt.Printf("Авторы: %s | Логотип: %s\n", strings.Join(p.Info.Authors, ", "), p.LogoPath())
	fmt.Printf("Теги: %s\n", strings.Join(p.Tags, ", "))

	nq := 0
	for _, r := range p.Rounds {
		kind := "обычный"
		if r.IsFinal() {
			kind = "финал"
		}
		fmt.Printf("\n=== Раунд %q (%s), тем: %d\n", r.Name, kind, len(r.Themes))
		for _, t := range r.Themes {
			fmt.Printf("  ── %s", t.Name)
			if t.Info.Comments != "" {
				fmt.Printf("  [%s]", t.Info.Comments)
			}
			fmt.Println()
			for _, q := range t.Questions {
				nq++
				var parts []string
				for _, it := range q.Body() {
					if it.IsRef {
						parts = append(parts, "["+it.Kind()+": "+it.Value+"]")
					} else {
						parts = append(parts, short(it.Value, 60))
					}
				}
				extra := ""
				if q.Kind() != siq.QSimple {
					extra = " <" + q.Kind()
					if ns := q.Param("price"); ns != nil && ns.NumberSet != nil {
						extra += fmt.Sprintf(" %d..%d/%d", ns.NumberSet.Minimum, ns.NumberSet.Maximum, ns.NumberSet.Step)
					}
					extra += ">"
				}
				fmt.Printf("     %5d%s %s → %s\n", q.Price, extra, strings.Join(parts, " "), strings.Join(q.Right, " / "))
			}
		}
	}

	fmt.Printf("\nИтого: раундов %d, вопросов %d, файлов в манифесте %d\n", len(p.Rounds), nq, len(p.Files))
	if m := a.MissingMedia(); len(m) > 0 {
		fmt.Printf("Не найдено в архиве (%d):\n", len(m))
		for _, x := range m {
			fmt.Println("  ", x)
		}
	} else {
		fmt.Println("Все медиа-ссылки найдены в архиве.")
	}
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
