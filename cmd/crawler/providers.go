//go:build !noproviders

package main

// Площадки — единственная точка, где бинарник встречается с адаптерами
// площадок (ADR-0018): пакет регистрирует их в реестре source. Без этого
// файла (go build -tags noproviders) ядро собирается и работает с пустым
// реестром — так выглядит сборка без приватных площадок.
import _ "github.com/niazleushkin/kino/providers/all"
