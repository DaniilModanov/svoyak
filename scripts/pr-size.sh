#!/bin/sh
# Размер PR: сколько строк он добавил и удалил относительно точки, где ветка отошла
# от main. Больше limit — ошибка (код 1), не удалось посчитать — тоже (код 2).
# Сравниваются коммиты, сеть не нужна. Переменные окружения:
#   PR_BASE — куда вливается PR (по умолчанию origin/main), PR_HEAD — его последний
#   коммит (по умолчанию HEAD).
set -eu

limit=4000

# Генерируются сами, поэтому не считаются, в какой бы папке ни лежали.
# Тесты и документация считаются.
set -- ':(top,exclude,glob)**/package-lock.json' ':(top,exclude,glob)**/go.sum'

# Имена файлов — просто байты, сортировка и сообщения git не зависят от языка системы.
export LC_ALL=C
# .gitattributes из PR не может объявить текст двоичным и спрятать его строки:
# атрибуты берутся из пустого дерева (git 2.41+, старый переменную не замечает).
GIT_ATTR_SOURCE=$(git hash-object -t tree /dev/null) || GIT_ATTR_SOURCE=
export GIT_ATTR_SOURCE

fail() {
	echo "pr-size: не удалось посчитать размер PR: $1" >&2
	exit 2
}

commit() { git rev-parse --verify --quiet --end-of-options "$1^{commit}"; }

shallow=$(git rev-parse --is-shallow-repository) || fail "это не репозиторий git"
[ "$shallow" = false ] || fail "история неполная (shallow clone), нужна вся: git fetch --unshallow"

base_ref=${PR_BASE-refs/remotes/origin/main}
head_ref=${PR_HEAD-HEAD}
base=$(commit "$base_ref") || fail "нет коммита «$base_ref», с которым сравнивать (git fetch origin?)"
head=$(commit "$head_ref") || fail "нет коммита «$head_ref»"
fork=$(git merge-base "$base" "$head") || fail "у «$base_ref» и «$head_ref» нет общего коммита"

# Строка numstat: <добавлено> <удалено> <файл> через табуляцию, у двоичных файлов «-».
# diff-tree не зависит от настроек diff.* пользователя. -M -l0 — искать переименования,
# сколько бы файлов ни было; переводы строк и табуляции в именах git экранирует.
stats=$(git -c core.quotePath=false diff-tree -r -M -l0 --numstat --no-ext-diff --no-textconv \
	"$fork" "$head" -- "$@") || fail "ошибка git diff-tree"

# Сначала итог, затем файлы от больших к меньшим.
files=$(printf '%s\n' "$stats" | awk -F '\t' '
	$0 == "" { next }
	NF < 3 || $1 !~ /^([0-9]+|-)$/ || $2 !~ /^([0-9]+|-)$/ { exit 1 }
	{ printf "%d\t+%d −%d\t%s\n", $1 + $2, $1, $2, $3 }
') || fail "непонятный ответ git diff-tree"
total=$(printf '%s\n' "$files" | awk '{ sum += $1 } END { printf "%d", sum }') || fail "ошибка awk"

if [ "$total" -le "$limit" ]; then
	echo "pr-size: изменено строк: $total, предел $limit — ок"
	exit 0
fi

{
	echo "pr-size: PR слишком большой: изменено строк: $total, предел $limit"
	echo "Самые большие файлы (всего, добавлено и удалено):"
	printf '%s\n' "$files" | sort -rn | head -n 10 | sed 's/^/  /'
	echo "Разбейте задачу на несколько PR поменьше: каждый — законченная часть, которую можно проверить отдельно."
} >&2
exit 1
