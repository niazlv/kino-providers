package anidub

import (
	"github.com/niazleushkin/kino/internal/adapter/providers/source"
	appprov "github.com/niazleushkin/kino/internal/app/provider"
)

func init() {
	source.Register(source.Spec{
		ID: ProviderID, Name: "AniDub", Kind: source.KindAnime,
		Note: "Аниме. Нестабильно: на проверке нашёл тайтл, но не отдал серий.",
		Settings: []source.Setting{{
			Env: "ANIDUB_SITE", Label: "Адрес сайта", Help: "Пусто — online.anidub.com.",
		}},
		New: func(env source.Env) (appprov.Provider, error) {
			return New(env.HTTP, env.Setting("ANIDUB_SITE")), nil
		},
	})
}
