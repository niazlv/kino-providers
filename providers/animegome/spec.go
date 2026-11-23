package animegome

import (
	"github.com/niazleushkin/kino/internal/adapter/providers/source"
	appprov "github.com/niazleushkin/kino/internal/app/provider"
)

func init() {
	source.Register(source.Spec{
		ID: ProviderID, Name: "AnimeGO.me", Kind: source.KindAnime, Egress: "direct",
		Note: "Аниме. Часть плееров открывается только с российского адреса.",
		New:  func(env source.Env) (appprov.Provider, error) { return New(env.HTTP), nil },
	})
}
