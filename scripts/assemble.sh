#!/usr/bin/env bash
#
# Полное дерево kino: ядро (github.com/niazlv/kino) + площадки из этого
# репозитория. Площадки — пакеты того же Go-модуля (ADR-0018), поэтому они
# не подключаются зависимостью, а кладутся в дерево ядра.
#
#   scripts/assemble.sh <каталог ядра>
#
# Рядом с каталогом ядра должен лежать kinopub-downloader: полный go.mod
# ссылается на ../kinopub-downloader. С какими коммитами ядра и утилиты эти
# площадки проверены — .github/core.ref и .github/kinopub-downloader.ref.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CORE=${1:?укажите каталог ядра}
die() { printf 'ОШИБКА: %s\n' "$*" >&2; exit 1; }

[[ -f "$CORE/go.mod" && -d "$CORE/internal" && -d "$CORE/cmd" ]] || die "$CORE — не дерево ядра kino"
[[ -f "$CORE/../kinopub-downloader/go.mod" ]] || die "рядом с ядром нет kinopub-downloader ($CORE/../kinopub-downloader)"

rsync -a --delete "$HERE/providers/" "$CORE/providers/"
for f in "$HERE"/cmd/*/providers.go; do
	d="$CORE/cmd/$(basename "$(dirname "$f")")"
	[[ -d "$d" ]] || die "в ядре нет $d — версии ядра и площадок разошлись"
	cp "$f" "$d/"
done
cp "$HERE/full/go.mod" "$CORE/go.mod"
cp "$HERE/full/go.sum" "$CORE/go.sum"
echo "площадки разложены в $CORE: $(ls "$CORE/providers" | grep -v -E '^(docs|all|README.md|env.example)$' | tr '\n' ' ')"
