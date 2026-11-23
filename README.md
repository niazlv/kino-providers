<div align="center">

<img src="https://raw.githubusercontent.com/niazlv/kino/main/web/apps/web/public/icon-192.png" width="96" height="96" alt="kino">

# kino-providers

**Площадки для [kino](https://github.com/niazlv/kino) — и полная сборка с ними.**<br>
Адаптеры к источникам видео, сервер и Android-приложение, которое работает и без сервера.

[![License: PolyForm Noncommercial 1.0.0](https://img.shields.io/badge/license-PolyForm%20Noncommercial%201.0.0-2ea44f)](LICENSE.md)
[![Core: niazlv/kino](https://img.shields.io/badge/core-niazlv%2Fkino-00ADD8?logo=github)](https://github.com/niazlv/kino)
![Android 7+](https://img.shields.io/badge/Android-7%2B-3DDC84?logo=android&logoColor=white)

</div>

---

[kino](https://github.com/niazlv/kino) — домашний кинотеатр, где у каждого своя
история просмотра. Ядро открыто отдельно и приходит без площадок: только
пример на открытых фильмах. Здесь — площадки к настоящим источникам и сборка,
которая берёт ядро нужной версии, кладёт их рядом и выпускает:

- **серверные образы** `ghcr.io/niazlv/kino-full-*` для amd64 и arm64;
- **Android-приложение** `ru.sorewa.kino` — клиент своего сервера и режим
  «на этом устройстве»: платформа целиком на телефоне, без сервера.

Готовые сборки — на странице [Releases](../../releases).

## Что внутри

| Каталог | Что |
|---|---|
| `providers/kinopub/` | kinopub: каталог, потоки, история аккаунта, вход по коду |
| `providers/animegome/`, `providers/animegofr/` | AnimeGO |
| `providers/lordfilm/` | ЛордФильм на балансере Alloha |
| `providers/filmix/` | Filmix |
| `providers/anilibria/`, `providers/anidub/` | Анилибрия, AniDub |
| `providers/jutsu/` | семейство «Джутсу», YummyAnime, общий код площадок на чужих плеерах |
| `providers/embeds/` | разбор плееров: Kodik, CVH, Alloha, Sibnet, AniBoom |
| `providers/sources/` | площадки-скрипты на JS, вшитые в сборку |
| `providers/all/` | подключает всё это к ядру |
| `providers/docs/` | заметки по площадкам |
| `providers/env.example` | их настройки: какие включены, порядок, ключи, маршруты |
| `cmd/*/providers.go` | точка встречи бинарников ядра с площадками |
| `full/go.mod`, `full/go.sum` | модуль полной сборки: ядро + площадки + kinopub-downloader |

Площадки — пакеты того же Go-модуля, что и ядро, и знают о нём только
протокол ([ADR-0018](https://github.com/niazlv/kino/blob/main/docs/adr/0018-core-and-providers.md)):
доменные типы, порты площадки, реестр `source` и `sitekit`.

## Как собирается

```bash
git clone https://github.com/niazlv/kino.git
git clone https://github.com/niazlv/kinopub-downloader.git
git clone https://github.com/niazlv/kino-providers.git

git -C kino checkout "$(cat kino-providers/.github/core.ref)"
git -C kinopub-downloader checkout "$(cat kino-providers/.github/kinopub-downloader.ref)"
kino-providers/scripts/assemble.sh kino     # площадки, cmd/*/providers.go и полный go.mod — в дерево ядра
```

Дальше — как в ядре: `cd kino && make up` (полная сборка сама соберётся из
родительского каталога с утилитой рядом), площадки и их ключи — из
`providers/env.example` в `.env`:

```bash
cat providers/env.example >> .env
```

Автосборка делает то же самое — [`.github/workflows/release.yml`](.github/workflows/release.yml):
по тегу `v*` собирает образы и APK, подписывает APK в отдельном шаге с ручным
подтверждением и выпускает релиз.

## Новая площадка

Пакет в `providers/` + `spec.go` с `source.Register` + строка в
`providers/all/all.go` (забытую ловит тест). Площадка-скрипт — файл `.js` в
`providers/sources/` ([справочник](https://github.com/niazlv/kino/blob/main/docs/script-sources.md)).
Проверка — `go run ./cmd/sourcekit check <id> -q "запрос" -fetch` в собранном
дереве.

## Ответственность

Это адаптеры к сторонним сайтам. Ни этот репозиторий, ни kino не содержат,
не хранят и не распространяют фильмы, сериалы и другие произведения; права
на них принадлежат правообладателям. Автор не связан с этими сайтами и не
отвечает за их содержимое. Подключать ли конкретный источник, соблюдать его
условия и законы своей страны — решение и ответственность того, кто
собирает приложение или разворачивает сервер.

## Лицензия

[PolyForm Noncommercial 1.0.0](LICENSE.md) — как у ядра: пользоваться, менять
и разворачивать для себя, семьи и друзей можно; любое коммерческое
использование — только с разрешения автора. Сторонние компоненты остаются под
своими лицензиями.
