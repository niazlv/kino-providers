package lordfilm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// Ранги озвучек: плеер балансера по умолчанию ставит свою (её он и
// показывает первой); оригинал и украинская — после русских.
const (
	rankDefault = 0
	rankRussian = 1
	rankOther   = 5
)

// maxEpisodeSec — длиннее серия не бывает, дальше «time» балансера — общая
// длина. Он берёт её с Кинопоиска, а у мини-сериалов там весь сезон:
// «Ночной администратор» — 358 мин на каждую серию, «Долгий путь на Север»
// — 519. Порог ниже задел бы настоящие серии: турецкие идут по два часа
// с лишним («Зимородок» — 120 мин у балансера), финалы бывают и длиннее.
// Выпуски телешоу длиннее и трёх часов (МастерШеф у kinopub — до 4 ч), но
// потерять у них оценку дешевле, чем показать шестичасовую серию.
// Делить на число серий нельзя: у «Ночного администратора» 358 мин — это
// только первый сезон из двух, вышло бы 30 мин вместо часа.
const maxEpisodeSec = 3 * 3600

// Episodes — серии в нумерации балансера: у сериала — его сезоны, у фильма
// — единственная «серия» 0/1, как у kinopub. Серии только с субтитрами —
// тоже серии: у свежих дорам других озвучек ещё нет, а субтитры у них либо
// вшиты в кадр, либо лежат рядом файлом, который плеер покажет сам.
//
// Длительность у балансера одна на тайтл, в минутах, поэтому у каждой
// серии она лишь оценка.
func (p *Provider) Episodes(ctx context.Context, ref kernel.ProviderRef) ([]dp.Episode, error) {
	t, err := p.title(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	dur := t.Minutes * 60
	if !t.Serial() {
		return []dp.Episode{{Ref: ref, SeasonNo: 0, EpisodeNo: 1, DurationSec: dur, DurationApprox: true}}, nil
	}
	// Общая длина вместо длины серии хуже пустой: витрина показала бы
	// шестичасовые серии, а прогресс без замера плеера взял бы её за
	// длину. Пустую заполнит площадка, знающая точную.
	if dur > maxEpisodeSec {
		dur = 0
	}
	var out []dp.Episode
	for sn, s := range t.Seasons {
		for en := range s.Episodes {
			out = append(out, dp.Episode{Ref: ref, SeasonNo: sn, EpisodeNo: en, DurationSec: dur, DurationApprox: true})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SeasonNo != out[j].SeasonNo {
			return out[i].SeasonNo < out[j].SeasonNo
		}
		return out[i].EpisodeNo < out[j].EpisodeNo
	})
	return out, nil
}

// subtitlesOnly — вариант «Субтитры» («Укр. Субтитры»): оригинальная дорожка
// и подписи, а не озвучка.
func subtitlesOnly(name string) bool {
	return strings.Contains(strings.ToLower(name), "субтитр")
}

// Resolve выдаёт поток серии в выбранной озвучке.
//
// Озвучка у балансера — отдельный файл (у фильма часть озвучек — дорожки
// одного файла, но и тогда каждая — свой поток), поэтому варианты
// перечисляются здесь, и выбор делается резолвом.
func (p *Provider) Resolve(ctx context.Context, req dp.ResolveRequest) (dp.Source, error) {
	t, iframe, err := p.iframe(ctx, req.Ref, req.Season, req.Episode)
	if err != nil {
		return dp.Source{}, err
	}

	pl, err := p.alloha.Player(ctx, iframe, p.site+"/")
	if err != nil {
		return dp.Source{}, err
	}
	files := filesOf(pl, t.Serial(), req.Season, req.Episode)
	opts := options(files, pl.Active)
	order := embeds.Order(opts, req.Variant, req.VariantLabel)
	if len(order) == 0 {
		return dp.Source{}, fmt.Errorf("lordfilm: %s s%de%d: вариант %q: %w",
			t.TokenMovie, req.Season, req.Episode, req.Variant, kernel.ErrNotFound)
	}

	var lastErr error
	for i, o := range order {
		if i >= 3 {
			break
		}
		if i > 0 {
			// Подпись страницы одноразовая: следующая попытка — со свежей.
			if pl, err = p.alloha.Player(ctx, iframe, p.site+"/"); err != nil {
				return dp.Source{}, err
			}
		}
		src, err := p.stream(ctx, pl, files[o.ID], req)
		if err != nil {
			lastErr = err
			if req.Variant != "" || errors.Is(err, context.Canceled) {
				break
			}
			continue
		}
		src.Variants = variants(opts)
		src.Variant = o.ID
		return src, nil
	}
	return dp.Source{}, fmt.Errorf("lordfilm: %s s%de%d: %w", t.TokenMovie, req.Season, req.Episode, lastErr)
}

// Voices — озвучки серии без выдачи потока: страница плеера балансера,
// без запроса самого файла.
func (p *Provider) Voices(ctx context.Context, ref kernel.ProviderRef, season, episode int) ([]dp.Voice, error) {
	t, iframe, err := p.iframe(ctx, ref, season, episode)
	if err != nil {
		return nil, err
	}
	pl, err := p.alloha.Player(ctx, iframe, p.site+"/")
	if err != nil {
		return nil, err
	}
	opts := options(filesOf(pl, t.Serial(), season, episode), pl.Active)
	out := make([]dp.Voice, 0, len(opts))
	for _, o := range opts {
		out = append(out, dp.Voice{Title: o.Title, Variant: o.ID, Player: o.Player})
	}
	return out, nil
}

// iframe — плеер балансера для серии: у сериала свой на серию, у фильма
// один на тайтл.
func (p *Provider) iframe(ctx context.Context, ref kernel.ProviderRef, season, episode int) (embeds.AllohaTitle, string, error) {
	t, err := p.title(ctx, ref.ItemID)
	if err != nil {
		return embeds.AllohaTitle{}, "", err
	}
	iframe := t.Iframe
	if t.Serial() {
		e, ok := t.Seasons[season].Episodes[episode]
		if !ok {
			return embeds.AllohaTitle{}, "", fmt.Errorf("lordfilm: %s s%de%d нет: %w", t.TokenMovie, season, episode, kernel.ErrNotFound)
		}
		if e.Iframe != "" {
			iframe = e.Iframe
		}
	}
	if iframe == "" {
		return embeds.AllohaTitle{}, "", fmt.Errorf("lordfilm: у %s нет плеера: %w", t.TokenMovie, kernel.ErrNotFound)
	}
	return t, iframe, nil
}

// filesOf — файлы этой серии по озвучкам. Режиссёрская версия фильма —
// отдельное произведение по длительности, прогресс с ней не сошёлся бы.
func filesOf(pl embeds.AllohaPlayer, serial bool, season, episode int) map[string]embeds.AllohaFile {
	out := map[string]embeds.AllohaFile{}
	for _, f := range pl.Files {
		if serial && (f.Season != season || f.Episode != episode) || f.DirectorsCut {
			continue
		}
		id := "t" + f.TranslationID
		if _, dup := out[id]; !dup {
			out[id] = f
		}
	}
	return out
}

func options(files map[string]embeds.AllohaFile, active embeds.AllohaFile) []embeds.Option {
	opts := make([]embeds.Option, 0, len(files))
	for id, f := range files {
		rank := rankRussian
		switch {
		case f.TranslationID == active.TranslationID:
			rank = rankDefault
		case foreign(f.Translation) || subtitlesOnly(f.Translation):
			rank = rankOther
		}
		opts = append(opts, embeds.Option{ID: id, Title: f.Translation, Player: "Alloha", Rank: rank})
	}
	// Порядок карты случаен, а Order сортирует устойчиво: без этого
	// равные по рангу озвучки шли бы в разном порядке от тикета к тикету.
	sort.Slice(opts, func(i, j int) bool {
		if opts[i].Rank != opts[j].Rank {
			return opts[i].Rank < opts[j].Rank
		}
		return opts[i].Title < opts[j].Title
	})
	return opts
}

// foreign — озвучка не на русском: оригинал или украинская.
func foreign(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "оригинал") || strings.Contains(n, "укр")
}

func variants(opts []embeds.Option) []dp.Variant {
	out := make([]dp.Variant, 0, len(opts))
	for _, o := range opts {
		out = append(out, dp.Variant{ID: o.ID, Title: o.Title, Player: o.Player})
	}
	return out
}

func (p *Provider) stream(ctx context.Context, pl embeds.AllohaPlayer, f embeds.AllohaFile, req dp.ResolveRequest) (dp.Source, error) {
	m, err := p.alloha.Media(ctx, pl, f.ID)
	if err != nil {
		return dp.Source{}, err
	}
	st, err := m.Stream(audioFor(f, m.Audios), req.Client.MaxHeight, av1(req.Client.Codecs), pl.Origin, time.Now())
	if err != nil {
		return dp.Source{}, err
	}
	rends := make([]dp.Rendition, 0, len(st.Heights))
	for _, h := range st.Heights {
		rends = append(rends, dp.Rendition{Height: h})
	}
	subs := subtitles(f, m.Subtitles)
	// Файлы субтитров шлюз тянет по тем же правилам, что и поток: их хост
	// обязан быть в списке тикета. Сейчас это тот же CDN, но полагаться на
	// это незачем.
	origins := st.AllowedOrigins
	for _, x := range subs {
		if o := embeds.OriginOf(x.URL); o != "" && !slices.Contains(origins, o) {
			origins = append(origins, o)
		}
	}
	return dp.Source{
		Protocol:       st.Protocol,
		URL:            st.URL,
		Headers:        st.Headers,
		AllowedOrigins: origins,
		ExpiresAt:      st.ExpiresAt,
		Passthrough:    true,
		// Рекламы внутри потоков не нашлось (hasEmbeddedAds=false), но
		// вклейка с чужого домена — известный приём: вырезаем, а не отдаём
		// отказ.
		DropOutsideOrigins: true,
		Renditions:         rends,
		Subtitles:          subs,
		Segments:           embeds.Segments(st.Skips),
	}, nil
}

// subtitles — субтитры файла. У балансера это отдельные VTT рядом с потоком
// (в плейлисте их нет), CDN пускает к ним только с Origin плеера — поэтому
// их отдаёт шлюз по тикету. В варианте «Субтитры» играет оригинальная
// дорожка, и подписи включаются сразу: «Укр. Субтитры» — украинские,
// остальные — русские, как у плеера балансера.
func subtitles(f embeds.AllohaFile, texts []embeds.AllohaText) []dp.TextTrack {
	out := make([]dp.TextTrack, 0, len(texts))
	for i, t := range texts {
		out = append(out, dp.TextTrack{
			ID: "s" + strconv.Itoa(i), Language: t.Language, Title: t.Label,
			URL: t.URL, Format: "vtt", Sidecar: true,
		})
	}
	if !subtitlesOnly(f.Translation) {
		return out
	}
	want := "rus"
	if strings.Contains(strings.ToLower(f.Translation), "укр") {
		want = "ukr"
	}
	for i, t := range texts {
		if textLang(t) == want {
			out[i].Default = true
			break
		}
	}
	return out
}

// textLang — язык субтитров трёхбуквенным кодом: из поля language, а без
// него — из подписи «(Russian) …».
func textLang(t embeds.AllohaText) string {
	switch l := strings.ToLower(t.Language); l {
	case "ru":
		return "rus"
	case "uk":
		return "ukr"
	case "":
	default:
		return l
	}
	l := strings.ToLower(t.Label)
	switch {
	case strings.HasPrefix(l, "(russian)"):
		return "rus"
	case strings.HasPrefix(l, "(ukrainian)"):
		return "ukr"
	}
	return ""
}

// audioFor — какая дорожка файла играет выбранную озвучку.
//
// Своя у озвучки — первая. «Украинский», «Оригинальный», «Субтитры» — не
// отдельные файлы, а дорожки файла дубляжа (BaseID), и сервер отдаёт их в
// одном порядке для всех; нужную выбирает плеер балансера, так же и здесь —
// по языку в подписи «(Ukrainian) …». «Субтитры» и «Укр. Субтитры» — это
// оригинал с подписями, а не украинская озвучка.
func audioFor(f embeds.AllohaFile, audios []embeds.AllohaAudio) int {
	if f.BaseID == "" {
		return 0
	}
	n := strings.ToLower(f.Translation)
	original := subtitlesOnly(n) || strings.Contains(n, "оригинал")
	for i, a := range audios {
		l := strings.ToLower(a.Label)
		switch {
		case original:
			if !strings.HasPrefix(l, "(russian)") && !strings.HasPrefix(l, "(ukrainian)") {
				return i
			}
		case strings.Contains(n, "укр"):
			if strings.HasPrefix(l, "(ukrainian)") || strings.Contains(l, "укр") {
				return i
			}
		default:
			if strings.Contains(l, n) {
				return i
			}
		}
	}
	return 0
}

// av1 — заявил ли клиент AV1. Сейчас витрина заявляет только avc1 и hvc1,
// но заявит — возьмём и 4K.
func av1(codecs []string) bool {
	for _, c := range codecs {
		c = strings.ToLower(c)
		if strings.HasPrefix(c, "av01") || c == "av1" {
			return true
		}
	}
	return false
}
