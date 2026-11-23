// Package sources — площадки-скрипты, вшитые в сборку (ADR-0017).
//
// Каждый *.js здесь — одна площадка; движок на устройстве и сервер
// подхватывают его без строчки кода на Go. Как написать площадку —
// docs/script-sources.md; как проверить — `go run ./cmd/sourcekit check <файл>`.
package sources

import "embed"

// FS — файлы площадок.
//
//go:embed *.js
var FS embed.FS
