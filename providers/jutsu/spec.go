package jutsu

import (
	"github.com/niazleushkin/kino/internal/adapter/providers/source"
	appprov "github.com/niazleushkin/kino/internal/app/provider"
)

func init() {
	for _, s := range []struct {
		id, name, note string
		egress         string
		hidden         bool
	}{
		{NetID, "Jut-su.net", "Аниме. Плееры — только с российского адреса.", "direct", false},
		{TVID, "Jutsu TV", "Аниме. Плееры — только с российского адреса.", "direct", false},
		{OrgID, "Jutsu-anime.org", "Аниме. Только Kodik; внешних номеров нет — склейка по названиям.", "direct", false},
		// jutsu-anime.ru с 01.11.2026 на «обслуживании»: каталог и плееры сняты.
		{RuID, "Jutsu-anime.ru", "Аниме. С 01.11.2026 площадка закрыта на обслуживание.", "direct", true},
	} {
		id := s.id
		source.Register(source.Spec{
			ID: id, Name: s.name, Note: s.note, Kind: source.KindAnime, Egress: s.egress, Hidden: s.hidden,
			New: func(env source.Env) (appprov.Provider, error) { return New(id, env.HTTP) },
		})
	}
	source.Register(source.Spec{
		ID: YummyID, Name: "YummyAnime", Kind: source.KindAnime,
		Note: "Аниме: CVH, Kodik и Alloha по одному каталогу.",
		Settings: []source.Setting{{
			Env: "YUMMY_APP_TOKEN", Label: "Ключ приложения", Secret: true,
			Help: "Ключ приложения api.yani.tv. Пусто — без него.",
		}},
		New: func(env source.Env) (appprov.Provider, error) {
			return NewYummy(env.HTTP, env.Setting("YUMMY_APP_TOKEN")), nil
		},
	})
}
