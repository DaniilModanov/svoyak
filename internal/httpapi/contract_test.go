package httpapi

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"strings"
	"testing"

	"svoyak/internal/entity"
	"svoyak/internal/usecase/game"
)

// contractFile — типы протокола для проверки web/static/app.js через tsc.
const contractFile = "../../web/types/contract.d.ts"

// contractTypes — всё, чем клиент и сервер обмениваются в JSON. Вложенные
// структуры тоже перечислены: тип, которого здесь нет, роняет тест.
func contractTypes() []reflect.Type {
	return []reflect.Type{
		reflect.TypeFor[createReq](),
		reflect.TypeFor[joinReq](),
		reflect.TypeFor[joinResp](),
		reflect.TypeFor[roomResp](),
		reflect.TypeFor[hostResp](),
		reflect.TypeFor[errorResp](),
		reflect.TypeFor[PackInfo](),
		reflect.TypeFor[entity.TimerSettings](),
		reflect.TypeFor[entity.TimerValues](),
		reflect.TypeFor[entity.TimerOptions](),
		reflect.TypeFor[entity.TimerPresetView](),
		reflect.TypeFor[game.Action](),
		reflect.TypeFor[game.View](),
		reflect.TypeFor[game.RoomInfo](),
		reflect.TypeFor[game.MeView](),
		reflect.TypeFor[game.LeftView](),
		reflect.TypeFor[game.Person](),
		reflect.TypeFor[game.SeatView](),
		reflect.TypeFor[game.PackView](),
		reflect.TypeFor[game.RoundView](),
		reflect.TypeFor[game.ThemeView](),
		reflect.TypeFor[game.CellView](),
		reflect.TypeFor[game.Content](),
		reflect.TypeFor[game.QuestionView](),
		reflect.TypeFor[game.LoadingView](),
		reflect.TypeFor[game.ShowmanVoteView](),
		reflect.TypeFor[game.AuctionView](),
		reflect.TypeFor[game.BidView](),
		reflect.TypeFor[game.SecretView](),
		reflect.TypeFor[game.WrittenView](),
		reflect.TypeFor[game.FinalView](),
		reflect.TypeFor[game.ResultView](),
		reflect.TypeFor[game.BestRoundView](),
		reflect.TypeFor[game.BestQuestionView](),
		reflect.TypeFor[game.FeedEntry](),
	}
}

// enumFiles — где описаны строковые типы протокола, в том порядке, в каком они идут в contractFile.
func enumFiles() []string {
	return []string{
		"../entity/role.go",
		"../entity/phase.go",
		"../usecase/game/types.go",
		"../entity/timers.go",
	}
}

// TestWebContract держит типы клиента равными структурам Go. Поменялся
// протокол — `make contract` обновит файл, а tsc покажет, что править в app.js.
func TestWebContract(t *testing.T) {
	t.Parallel()
	want := renderContract(t)
	if os.Getenv("UPDATE_CONTRACT") != "" {
		if err := os.WriteFile(contractFile, []byte(want), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(contractFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s не совпадает со структурами Go: запустите `make contract`", contractFile)
	}
}

func renderContract(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("// Сгенерировано из структур Go: `make contract`. Не править вручную.\n")

	known := map[string]bool{}
	for _, file := range enumFiles() {
		for _, enum := range stringEnums(t, file) {
			known[enum.name] = true
			fmt.Fprintf(&b, "\nexport type %s =\n  | '%s';\n", enum.name, strings.Join(enum.values, "'\n  | '"))
		}
	}
	for _, typ := range contractTypes() {
		known[tsName(typ)] = true
	}
	for _, typ := range contractTypes() {
		fmt.Fprintf(&b, "\nexport interface %s {\n", tsName(typ))
		for i := range typ.NumField() {
			f := typ.Field(i)
			name, options, _ := strings.Cut(f.Tag.Get("json"), ",")
			fieldType := f.Type
			if options == "omitempty" {
				name += "?"
				if fieldType.Kind() == reflect.Pointer { // вместо null поля просто нет
					fieldType = fieldType.Elem()
				}
			}
			fmt.Fprintf(&b, "  %s: %s;\n", name, tsType(t, fieldType, known))
		}
		b.WriteString("}\n")
	}
	return b.String()
}

// tsName — имя типа в TypeScript: createReq → CreateReq.
func tsName(typ reflect.Type) string {
	return strings.ToUpper(typ.Name()[:1]) + typ.Name()[1:]
}

func tsType(t *testing.T, typ reflect.Type, known map[string]bool) string {
	t.Helper()
	if name := typ.Name(); name != "" && known[tsName(typ)] {
		return tsName(typ)
	}
	switch typ.Kind() { //nolint:exhaustive // остальные виды в протоколе не встречаются, их ловит t.Fatalf ниже
	case reflect.String:
		if typ.Name() == "string" {
			return "string"
		}
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int64:
		return "number"
	case reflect.Slice:
		// Пустой список приходит как [], а не null: см. checkViews в game.
		return tsType(t, typ.Elem(), known) + "[]"
	case reflect.Pointer:
		return tsType(t, typ.Elem(), known) + " | null"
	}
	t.Fatalf("тип %s не описан в contractTypes", typ)
	return ""
}

type stringEnum struct {
	name   string
	values []string
}

// stringEnums собирает из исходника именованные строковые типы и их константы.
func stringEnums(t *testing.T, file string) []stringEnum {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var enums []stringEnum
	index := map[string]int{}
	ast.Inspect(parsed, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Values) != 1 {
			return true
		}
		typ, isNamed := spec.Type.(*ast.Ident)
		value, isLiteral := spec.Values[0].(*ast.BasicLit)
		if !isNamed || !isLiteral || value.Kind != token.STRING {
			return true
		}
		i, seen := index[typ.Name]
		if !seen {
			i = len(enums)
			index[typ.Name] = i
			enums = append(enums, stringEnum{name: typ.Name})
		}
		enums[i].values = append(enums[i].values, strings.Trim(value.Value, `"`))
		return true
	})
	return enums
}
