package embeds

import (
	"strings"

	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

// Option — озвучка у конкретного плеера, из которой можно выбирать.
type Option struct {
	ID     string
	Title  string
	Player string
	// Rank — чем меньше, тем охотнее выбирается по умолчанию: плеер с 1080p
	// и суточной ссылкой лучше плеера с 720p.
	Rank int
}

// Subtitles — вариант с субтитрами, а не озвучкой. По умолчанию озвучка
// предпочтительнее: так смотрит большинство, и так же решает плеер площадки.
func (o Option) Subtitles() bool {
	return strings.Contains(strings.ToLower(o.Title), "субтитр")
}

// Order — в каком порядке пробовать варианты.
//
// Явный номер — только он: человек выбрал его руками, подмена молчанием
// недопустима. Подпись (запомненная студия) — все варианты этой студии
// первыми, по рангу плеера, дальше остальные. Без предпочтений — озвучки
// раньше субтитров, внутри — по рангу плеера.
func Order(opts []Option, id, label string) []Option {
	if id != "" {
		for _, o := range opts {
			if o.ID == id {
				return []Option{o}
			}
		}
		return nil
	}
	want := normLabel(label)
	out := append([]Option(nil), opts...)
	score := func(o Option) int {
		s := o.Rank
		if o.Subtitles() {
			s += 100
		}
		if want != "" && normLabel(o.Title) == want {
			s -= 1000
		}
		return s
	}
	// Стабильная сортировка вставками: вариантов единицы.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && score(out[j]) < score(out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// normLabel сводит подписи студий: «AniLibria», «AnilibriaTV» и
// «AniLibria.TV» — одна студия у разных плееров. Правило общее с плеером
// и с единым списком озвучек — provider.VoiceKey.
func normLabel(s string) string {
	return dp.VoiceKey(s)
}

// SameLabel — одна ли это студия под разными написаниями.
func SameLabel(a, b string) bool {
	na, nb := normLabel(a), normLabel(b)
	return na != "" && na == nb
}
