//go:build !noproviders

package main

// Площадки — единственная точка, где бинарник встречается с адаптерами
// площадок (ADR-0018): пакет регистрирует их в реестре source. Без этого
// файла (go build -tags noproviders) движок собирается и работает с пустым
// реестром — так выглядит сборка без приватных площадок.

import (
	"os"

	_ "github.com/niazleushkin/kino/providers/all"
)

func init() {
	// Площадки движка по умолчанию: anilibria без всякой авторизации + kinopub
	// с токеном из окружения (KINOPUB_TOKEN). Явный PROVIDERS перекрывает.
	if os.Getenv("PROVIDERS") == "" {
		os.Setenv("PROVIDERS", "anilibria,kinopub")
	}
	// Секрет OAuth-клиента задан, а id нет — публичный id официального клиента: без
	// пары хранитель не продлит сессию, выданную входом по коду.
	if os.Getenv("KINOPUB_CLIENT_SECRET") != "" && os.Getenv("KINOPUB_CLIENT_ID") == "" {
		os.Setenv("KINOPUB_CLIENT_ID", "android")
	}
}
