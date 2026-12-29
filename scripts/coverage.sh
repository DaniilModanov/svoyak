#!/bin/sh
# Порог покрытия: scripts/coverage.sh <профиль> <цель>=<минимум, %>...
# Цель — total или путь пакета (вместе с вложенными). Считаются операторы, как в
# `go tool cover`, но без округления вверх: 80.59 % не проходит порог 80.6.
set -eu

profile=$1
shift

awk -v goals="$*" '
	# Строка профиля: <файл>:<диапазон> <число операторов> <сколько раз выполнен>.
	NR > 1 {
		file = $1
		sub(/:[^:]*$/, "", file)
		n = split(goals, goal, " ")
		for (i = 1; i <= n; i++) {
			split(goal[i], kv, "=")
			if (kv[1] == "total" || index(file, kv[1] "/") == 1) {
				all[i] += $2
				if ($3 > 0) covered[i] += $2
			}
		}
	}
	END {
		n = split(goals, goal, " ")
		if (n == 0) { print "coverage: не задан ни один порог"; exit 1 }
		for (i = 1; i <= n; i++) {
			split(goal[i], kv, "=")
			if (!all[i]) {
				printf "coverage: %s — нет в профиле\n", kv[1]
				bad = 1
				continue
			}
			ok = covered[i] * 100 >= kv[2] * all[i]
			printf "coverage: %-12s %.2f%% (%d из %d), порог %s%% — %s\n", \
				kv[1], covered[i] * 100 / all[i], covered[i], all[i], kv[2], ok ? "ок" : "НИЖЕ ПОРОГА"
			if (!ok) bad = 1
		}
		exit bad
	}
' "$profile"
