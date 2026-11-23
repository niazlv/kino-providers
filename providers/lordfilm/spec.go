package lordfilm

import (
	"github.com/niazleushkin/kino/internal/adapter/providers/source"
	appprov "github.com/niazleushkin/kino/internal/app/provider"
)

func init() {
	source.Register(source.Spec{
		ID: ProviderID, Name: "ЛордФильм", Kind: source.KindGeneral, Lookup: true,
		Note: "Сериалы и фильмы через балансер Alloha. С ключом Alloha — весь каталог и быстрее.",
		Settings: []source.Setting{{
			Env: "LORDFILM_ALLOHA_TOKEN", Label: "Токен Alloha", Secret: true,
			Help: "Токен партнёра у балансера. Пусто — плееры со страниц сайта.",
		}},
		New: func(env source.Env) (appprov.Provider, error) {
			return New(env.HTTP, env.Setting("LORDFILM_ALLOHA_TOKEN")), nil
		},
	})
}
