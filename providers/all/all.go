// Package all подключает все площадки к ядру: импорт пакета площадки
// регистрирует её Spec (source.Register в его spec.go); здесь же — вшитые
// скрипты и разбор чужих плееров для хоста скриптов (players.go).
//
// Бинарники берут этот пакет одним пустым импортом в cmd/*/providers.go —
// единственное место, где ядро встречается с площадками (ADR-0018).
//
// Новая площадка = её пакет + одна строка здесь. Забытую строку ловит
// TestEveryProviderIsImported.
package all

import (
	"github.com/niazleushkin/kino/internal/adapter/providers/script"
	_ "github.com/niazleushkin/kino/providers/anidub"
	_ "github.com/niazleushkin/kino/providers/anilibria"
	_ "github.com/niazleushkin/kino/providers/animegofr"
	_ "github.com/niazleushkin/kino/providers/animegome"
	_ "github.com/niazleushkin/kino/providers/filmix"
	_ "github.com/niazleushkin/kino/providers/jutsu"
	_ "github.com/niazleushkin/kino/providers/kinopub"
	_ "github.com/niazleushkin/kino/providers/lordfilm"
	"github.com/niazleushkin/kino/providers/sources"
)

func init() {
	// Площадки-скрипты, вшитые в сборку (ADR-0017): хост скриптов — ядро,
	// сами файлы — площадки.
	script.Bundle(sources.FS)
}
