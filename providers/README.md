# providers/ — площадки

Всё, что относится к конкретным площадкам и чужим плеерам, — здесь и только
здесь. Каталог — будущий приватный репозиторий (ADR-0018): ядро платформы
публикуется без него и собирается без него (`go build -tags noproviders`).
Пример площадки, который едет в публичный снимок, — `examples/demo`.

| Каталог | Что |
|---|---|
| `kinopub/` (+ `kpauth/`) | kinopub: каталог, потоки, история аккаунта, хранитель входа, вход по коду |
| `animegome/`, `animegofr/` | AnimeGO (.me, .fr) |
| `lordfilm/` | ЛордФильм и балансер Alloha |
| `filmix/` | Filmix |
| `anilibria/`, `anidub/` | Анилибрия, AniDub |
| `jutsu/` | семейство «Джутсу», YummyAnime, общий код площадок на чужих плеерах (`NewSite`) |
| `embeds/` | разбор чужих плееров: Kodik, CVH, Alloha, Sibnet, AniBoom |
| `sources/` | площадки-скрипты, вшитые в сборку (`*.js`) |
| `all/` | подключает всё это к ядру (регистрация, плееры для хоста скриптов, вшитые скрипты) |
| `docs/` | заметки по площадкам |

## Правило границы

- Ядро (`internal/`, `pkg/`) **не импортирует** `providers/`. Бинарники
  встречаются с площадками только в `cmd/*/providers.go` — одной строкой
  `import _ ".../providers/all"`.
- Площадки импортируют из ядра **только протокол**: `internal/domain/*`,
  `internal/app/provider`, `internal/app/matching`,
  `internal/adapter/providers/{source,sitekit,providertest}`, `pkg/*`.
- Чего ядро не должно знать о площадке по имени — объявляется в её
  `source.Spec`: `Default`, `History`, `TitleBridge`, `VoiceNames`, `Login`.

Проверка — `make boundaries` (`scripts/check-boundaries.sh`).

## Новая площадка

Пакет здесь + `spec.go` с `source.Register` + строка в `all/all.go`
(забытую ловит тест). Площадка-скрипт — файл в `sources/` (справочник —
`docs/script-sources.md` в ядре). Проверка — `go run ./cmd/sourcekit check`.
