package anilibria

import (
	"github.com/niazleushkin/kino/internal/adapter/providers/source"
	appprov "github.com/niazleushkin/kino/internal/app/provider"
)

func init() {
	source.Register(source.Spec{
		ID: ProviderID, Name: "Анилибрия", Kind: source.KindAnime,
		Note: "Аниме. Играет без ключей и VPN.",
		Settings: []source.Setting{{
			Env: "ANILIBRIA_API", Label: "Адрес API",
			Help: "Пусто — " + DefaultAPI + ". Зеркала меняются, код их не знает.",
		}},
		New: func(env source.Env) (appprov.Provider, error) {
			return New(env.HTTP, env.Setting("ANILIBRIA_API")), nil
		},
	})
}
