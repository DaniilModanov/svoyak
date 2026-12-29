#!/bin/sh
# Сервер для игры через Tailscale Funnel: scripts/funnel-server.sh [порт]
# Слушает только этот компьютер и печатает команду, которой владелец сам откроет
# доступ из интернета. Настройки Tailscale скрипт читает, но не меняет.
set -eu

port=${1:-8080}

tailscale=tailscale
if ! command -v tailscale >/dev/null 2>&1; then
	app=/Applications/Tailscale.app/Contents/MacOS/Tailscale
	if [ -x "$app" ]; then tailscale=$app; fi
fi

cat <<EOF
Сервер доступен только с этого компьютера: http://127.0.0.1:$port
Чтобы открыть его всему интернету, выполните в другом окне терминала:

    $tailscale funnel $port

Команда напечатает адрес https://….ts.net — его и отправляйте друзьям.
Закрыть доступ — Ctrl+C в том окне. Подробнее: README, «Через интернет (Tailscale Funnel)».

EOF

if "$tailscale" funnel status 2>/dev/null | grep -q 'Funnel on'; then
	echo "ВНИМАНИЕ: Funnel уже открыт. Если он ведёт на порт $port, игра сразу доступна из интернета." >&2
	echo "Проверить: $tailscale funnel status" >&2
fi

# Пока сервер работает, Mac не засыпает сам. exec сохраняет номер процесса,
# поэтому caffeinate закончится вместе с сервером.
if command -v caffeinate >/dev/null 2>&1; then
	caffeinate -i -w $$ &
fi

# X-Forwarded-For Funnel всегда ставит сам, поверх того, что прислал клиент.
exec "${GO:-go}" run ./cmd/server -addr "127.0.0.1:$port" -client-ip-header X-Forwarded-For
