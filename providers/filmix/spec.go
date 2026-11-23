package filmix

import (
	"strconv"

	"github.com/niazleushkin/kino/internal/adapter/providers/source"
	appprov "github.com/niazleushkin/kino/internal/app/provider"
)

func init() {
	source.Register(source.Spec{
		ID: ProviderID, Name: "Filmix", Kind: source.KindGeneral, Lookup: true,
		Note: "Фильмы и сериалы. Без ключа — до 720p, с ключом PRO+ — до 4K.",
		Settings: []source.Setting{
			{Env: "FILMIX_TOKEN", Label: "Токен Filmix", Secret: true,
				Help: "Токен устройства (filmix.my/consoles). Пусто — гость, до 720p."},
			{Env: "FILMIX_API", Label: "Адрес API", Help: "Пусто — адрес по умолчанию; домены меняются."},
			{Env: "FILMIX_MAX_HEIGHT", Label: "Потолок качества",
				Help: "Пусто — 720 без токена и 2160 с токеном."},
		},
		New: func(env source.Env) (appprov.Provider, error) {
			maxH, _ := strconv.Atoi(env.Setting("FILMIX_MAX_HEIGHT"))
			return New(env.HTTP, env.Setting("FILMIX_API"), env.Setting("FILMIX_TOKEN"), maxH), nil
		},
	})
}
