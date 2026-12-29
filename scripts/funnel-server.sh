#!/bin/sh
# Сервер для игры через Tailscale Funnel: scripts/funnel-server.sh [порт]
# Слушает только этот компьютер. Когда он действительно ответил, печатает ключ
# хозяина и команду, которой владелец сам откроет доступ из интернета. Настройки
# Tailscale скрипт читает, но не меняет.
#
# KEY_FILE — файл со своим ключом; без него ключ каждый раз новый. Ключ не
# попадает ни в аргументы программ, ни в их окружение, ни в лог сервера.
set -eu

fail() {
	echo "$*" >&2
	exit 1
}

# Случайные буквы и цифры, без похожих друг на друга.
random() { LC_ALL=C tr -dc 'abcdefghjkmnpqrstuvwxyz23456789' </dev/urandom | head -c "$1"; }

port=${1:-8080}
case $port in
'' | *[!0-9]* | 0* | ??????*) fail "Неверный порт «$port»: нужно число от 1 до 65535, например 8080." ;;
esac
[ "$port" -le 65535 ] || fail "Неверный порт «$port»: нужно число от 1 до 65535, например 8080."
url=http://127.0.0.1:$port

unset key
if [ -n "${KEY_FILE:-}" ]; then
	[ -r "$KEY_FILE" ] || fail "Не читается файл с ключом: $KEY_FILE"
	key=$(tr -d '\r\n' <"$KEY_FILE")
	[ -n "$key" ] || fail "В файле $KEY_FILE нет ключа."
	shown="ваш, из файла $KEY_FILE"
else
	key=$(random 5)-$(random 5)-$(random 5)-$(random 5)
	shown=$key
fi
instance=$(random 20)

# Код 7 — соединиться не с кем. Любой другой: порт занят, и открыть его интернету
# значило бы показать всем чужую программу.
taken=0
curl -s -o /dev/null --noproxy '*' --max-time 3 "$url/" || taken=$?
[ "$taken" -eq 7 ] || fail "Порт $port уже занят другой программой. Закройте её или выберите другой порт: make funnel-server PORT=9000"

cd "$(dirname "$0")/.."

tailscale=tailscale
if ! command -v tailscale >/dev/null 2>&1; then
	app=${TAILSCALE_APP:-/Applications/Tailscale.app/Contents/MacOS/Tailscale}
	if [ -x "$app" ]; then
		tailscale=$app
	else
		echo "Tailscale не найден: сервер запустится, но открыть его интернету будет нечем. См. README, «Через интернет»." >&2
	fi
fi
if "$tailscale" funnel status 2>/dev/null | grep -q 'Funnel on'; then
	echo "ВНИМАНИЕ: Funnel уже открыт. Если он ведёт на порт $port, игра сразу доступна из интернета." >&2
	echo "Проверить: $tailscale funnel status" >&2
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 130' INT TERM HUP
echo "Собираем сервер…"
"${GO:-go}" build -o "$tmp/svoyak" ./cmd/server

# Ждёт в фоне, пока на порту ответит именно этот сервер: только он знает метку
# instance. $$ — номер процесса, которым сервер станет после exec.
announce() {
	tries=0
	until curl -s --noproxy '*' --max-time 2 "$url/api/host" 2>/dev/null | grep -q "\"instance\":\"$instance\""; do
		tries=$((tries + 1))
		if ! kill -0 $$ 2>/dev/null; then
			echo "Сервер не запустился, причина выше. Доступ из интернета не открывайте." >&2
			return
		fi
		if [ "$tries" -ge 150 ]; then
			echo "Сервер не отвечает на порту $port. Доступ из интернета не открывайте." >&2
			return
		fi
		sleep 0.2
	done
	cat <<-EOF

		Сервер работает и доступен только с этого компьютера: $url
		Ключ хозяина: $shown
		Страница спросит его, когда вы будете создавать игру. Друзьям он не нужен, не пересылайте его.

		Чтобы открыть игру всему интернету, выполните в другом окне терминала:

		    $tailscale funnel $port

		Команда напечатает адрес https://….ts.net — откройте игру по нему и пригласите друзей оттуда.
		Закрыть доступ — Ctrl+C в том окне. Подробнее: README, «Через интернет (Tailscale Funnel)».

	EOF
}
(
	trap - EXIT
	announce
	rm -rf "$tmp" # работающей программе её файл уже не нужен
) &

# Пока сервер работает, Mac не засыпает сам. exec сохраняет номер процесса,
# поэтому caffeinate закончится вместе с сервером.
if command -v caffeinate >/dev/null 2>&1; then
	caffeinate -i -w $$ &
fi

# X-Forwarded-For Funnel всегда ставит сам, поверх того, что прислал клиент.
exec "$tmp/svoyak" -addr "127.0.0.1:$port" -client-ip-header X-Forwarded-For \
	-instance "$instance" -host-key-file - <<EOF
$key
EOF
