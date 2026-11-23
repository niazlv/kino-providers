package animegome

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// Плееры площадки и их ранг по умолчанию: CVH и AniBoom отдают 1080p,
// Kodik — 720p, Sibnet — один MP4 неизвестного качества.
var players = map[string]struct {
	name string
	rank int
}{
	"26": {"CVH", 1},
	"24": {"AniBoom", 2},
	"19": {"Kodik", 3},
	"1":  {"Sibnet", 4},
}

// Episodes — серии в нумерации площадки: сезон 1 у сериала, 0/1 у фильма.
// Длительность — одна на страницу, в минутах: у серий она лишь оценка.
//
// Анонс ближайшей серии площадка ставит в список заранее, и до 2026-11-15
// он уезжал в каталог за неделю до выхода: витрина и «Новые серии» на ТВ
// его показывали, а плеер отвечал «нет этой серии» («В поисках зомби» 7,
// «Переродившаяся великая святая» 9). Поэтому у невышедшего тайтла хвост
// списка сверяется с видео серии.
func (p *Provider) Episodes(ctx context.Context, ref kernel.ProviderRef) ([]dp.Episode, error) {
	pg, err := p.page(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	dur := pg.Minutes * 60
	if pg.Movie {
		return []dp.Episode{{Ref: ref, SeasonNo: 0, EpisodeNo: 1, DurationSec: dur, DurationApprox: true}}, nil
	}
	pi, err := p.player(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	eps := pi.Episodes
	if !pg.finished() {
		eps = p.dropAnnounced(ctx, pg, eps)
	}
	out := make([]dp.Episode, 0, len(eps))
	for _, e := range eps {
		out = append(out, dp.Episode{Ref: ref, SeasonNo: 1, EpisodeNo: e.Number, DurationSec: dur, DurationApprox: true})
	}
	return out, nil
}

// maxAnnounced — сколько серий с конца сверять. Площадка ставит анонс
// одной-двух ближайших; у анонсированного тайтла, где не вышло ничего,
// сверка не опрашивает весь сезон.
const maxAnnounced = 13

// dropAnnounced снимает с конца списка серии, у которых видео ещё нет, —
// до первой вышедшей. Серия, которую проверить не вышло, остаётся: лучше
// лишняя серия, чем пропавшая настоящая. Вышедшая серия уже в кеше
// кнопок, и резолв её не переспрашивает.
func (p *Provider) dropAnnounced(ctx context.Context, pg titlePage, eps []episode) []episode {
	out := slices.Clone(eps)
	slices.SortStableFunc(out, func(a, b episode) int { return cmp.Compare(a.Number, b.Number) })
	for i := 0; i < maxAnnounced && len(out) > 0; i++ {
		if _, err := p.episodeEmbeds(ctx, pg, out[len(out)-1]); !errors.Is(err, errAnnounced) {
			break
		}
		out = out[:len(out)-1]
	}
	return out
}

// errAnnounced — серия в списке есть, видео нет: «Эпизод выйдет 21 ноября».
var errAnnounced = errors.New("ещё не вышла")

// embedsFor — кнопки плееров серии. У фильма они приходят сразу с плеером.
func (p *Provider) embedsFor(ctx context.Context, pg titlePage, number int) ([]embed, error) {
	pi, err := p.player(ctx, pg.Slug)
	if err != nil {
		return nil, err
	}
	if pg.Movie || len(pi.Episodes) == 0 {
		return pi.Embeds, nil
	}
	var ep episode
	for _, e := range pi.Episodes {
		if e.Number == number {
			ep = e
		}
	}
	if ep.ID == "" {
		return nil, fmt.Errorf("animego.me: %s: серии %d нет: %w", pg.Slug, number, kernel.ErrNotFound)
	}
	return p.episodeEmbeds(ctx, pg, ep)
}

// episodeEmbeds — кнопки плееров одной серии сериала.
func (p *Provider) episodeEmbeds(ctx context.Context, pg titlePage, ep episode) ([]embed, error) {
	if em, ok := p.videos.Get(ep.ID); ok {
		return em, nil
	}
	var v struct {
		NumVideos int    `json:"numVideos"`
		Content   string `json:"content"`
	}
	if err := p.ajax(ctx, "/player/videos/"+ep.ID, base+"/anime/"+pg.Slug, &v); err != nil {
		return nil, err
	}
	if v.NumVideos == 0 {
		return nil, fmt.Errorf("animego.me: %s e%d: %w: %w", pg.Slug, ep.Number, errAnnounced, kernel.ErrNotFound)
	}
	em := parseEmbeds(v.Content)
	p.videos.Put(ep.ID, em)
	return em, nil
}

// Resolve выдаёт поток серии в выбранной озвучке.
//
// Вариант — пара «озвучка площадки : плеер» («2:26» — AniLibria через CVH).
// Номер озвучки у площадки общий для всех серий тайтла, поэтому выбор
// переживает переход к следующей серии.
func (p *Provider) Resolve(ctx context.Context, req dp.ResolveRequest) (dp.Source, error) {
	pg, opts, byID, err := p.options(ctx, req.Ref, req.Episode)
	if err != nil {
		return dp.Source{}, err
	}
	order := embeds.Order(opts, req.Variant, req.VariantLabel)
	if len(order) == 0 {
		return dp.Source{}, fmt.Errorf("animego.me: %s e%d: вариант %q: %w", pg.Slug, req.Episode, req.Variant, kernel.ErrNotFound)
	}

	var errs []error
	for i, o := range order {
		if i >= 4 {
			break
		}
		st, err := p.stream(ctx, pg, byID[o.ID], req)
		if err != nil {
			errs = append(errs, err)
			if req.Variant != "" {
				break
			}
			continue
		}
		return toSource(st, opts, o), nil
	}
	return dp.Source{}, fmt.Errorf("animego.me: %s e%d: %w", pg.Slug, req.Episode, errors.Join(errs...))
}

// Voices — озвучки серии без выдачи потока: страница, плееры серии и
// список CVH — всё то, что резолв всё равно спрашивает первым и держит в
// кеше.
func (p *Provider) Voices(ctx context.Context, ref kernel.ProviderRef, _, episode int) ([]dp.Voice, error) {
	_, opts, _, err := p.options(ctx, ref, episode)
	if err != nil {
		return nil, err
	}
	out := make([]dp.Voice, 0, len(opts))
	for _, o := range opts {
		out = append(out, dp.Voice{Title: o.Title, Variant: o.ID, Player: o.Player})
	}
	return out, nil
}

// options — варианты серии: пары «озвучка : плеер» с кнопок площадки, без
// незнакомых плееров и без CVH, которого у самого CVH нет.
func (p *Provider) options(ctx context.Context, ref kernel.ProviderRef, episode int) (
	titlePage, []embeds.Option, map[string]embed, error) {
	pg, err := p.page(ctx, ref.ItemID)
	if err != nil {
		return titlePage{}, nil, nil, err
	}
	em, err := p.embedsFor(ctx, pg, episode)
	if err != nil {
		return titlePage{}, nil, nil, err
	}
	byID := map[string]embed{}
	var opts []embeds.Option
	for _, e := range em {
		pl, ok := players[e.ProviderID]
		if !ok {
			continue // незнакомый плеер — лучше промолчать, чем показать нерабочий вариант
		}
		id := e.Translation + ":" + e.ProviderID
		if _, dup := byID[id]; dup {
			continue
		}
		byID[id] = e
		opts = append(opts, embeds.Option{ID: id, Title: e.Dubbing, Player: pl.name, Rank: pl.rank})
	}
	// Кнопки CVH площадка рисует по своей базе, а сам CVH тайтл может уже
	// не отдавать: у «Великого из бродячих псов 3» (сверено 2026-10-03)
	// кнопки CVH стояли у семи озвучек при пустом списке CVH. Резолв тратил
	// на них все попытки и отвечал «не найдено», хотя Kodik и Sibnet серию
	// отдают, а меню плеера предлагало озвучки, которые не запустятся.
	// Список CVH — один запрос на тайтл, и потоку он всё равно нужен.
	// Не ответил — варианты остаются: решит сам резолв.
	if mal := malOf(em); mal != "" {
		pl, err := p.cvhList(ctx, cvhPub, "mali", mal)
		if err == nil || errors.Is(err, kernel.ErrNotFound) {
			opts = keepPlayableCVH(opts, byID, pl, episode, pg.Movie)
		}
	}
	return pg, opts, byID, nil
}

func (p *Provider) stream(ctx context.Context, pg titlePage, e embed, req dp.ResolveRequest) (embeds.Stream, error) {
	referer := base + "/"
	switch e.ProviderID {
	case "24":
		st, _, err := embeds.AniBoom(ctx, p.c, e.URL, referer)
		return st, err
	case "19":
		kp, err := p.kodik.Page(ctx, e.URL, referer)
		if err != nil {
			return embeds.Stream{}, err
		}
		return p.kodik.Stream(ctx, kp, kp.VType, kp.VID, kp.VHash, req.Client.MaxHeight)
	case "1":
		return embeds.Sibnet(ctx, p.c, e.URL, referer)
	case "26":
		return p.cvhStream(ctx, pg, e, req)
	}
	return embeds.Stream{}, fmt.Errorf("animego.me: плеер %s: %w", e.Provider, kernel.ErrInvalidInput)
}

// cvhStream — поток CVH. Страница iframe площадки говорит номер MAL,
// номер площадки у CVH и студию так, как её пишет CVH («AnilibriaTV»).
func (p *Provider) cvhStream(ctx context.Context, pg titlePage, e embed, req dp.ResolveRequest) (embeds.Stream, error) {
	resp, err := p.c.Get(ctx, e.URL, map[string]string{"Referer": base + "/anime/" + pg.Slug, "Accept": "text/html"})
	if err != nil {
		return embeds.Stream{}, err
	}
	if resp.Status != 200 {
		return embeds.Stream{}, fmt.Errorf("cvh: iframe HTTP %d: %w", resp.Status, statusKind(resp.Status))
	}
	a := videoPlayerAttrs(resp.Text())
	mal, pub, aggr := a["data-title-id"], a["data-publisher-id"], a["data-aggregator"]
	voice := a["priority-voice"]
	if voice == "" {
		if u, err := url.Parse(embedsAbs(e.URL)); err == nil {
			voice = u.Query().Get("dubbing")
		}
	}
	if mal == "" || pub == "" {
		return embeds.Stream{}, fmt.Errorf("cvh: iframe без номера тайтла: %w", kernel.ErrUnavailable)
	}
	if aggr == "" {
		aggr = "mali"
	}
	pl, err := p.cvhList(ctx, pub, aggr, mal)
	if err != nil {
		return embeds.Stream{}, err
	}
	var fallback *embeds.CVHItem
	for i, it := range pl.Items {
		if !pg.Movie && it.Episode != req.Episode {
			continue
		}
		if strings.EqualFold(it.VoiceStudio, voice) {
			v, err := p.cvh.Video(ctx, it.VKID)
			return v.Stream, err
		}
		if fallback == nil && embeds.SameLabel(it.Voice(), e.Dubbing) {
			fallback = &pl.Items[i]
		}
	}
	if fallback != nil {
		v, err := p.cvh.Video(ctx, fallback.VKID)
		return v.Stream, err
	}
	return embeds.Stream{}, fmt.Errorf("cvh: %s e%d: %w", voice, req.Episode, kernel.ErrNotFound)
}

// cvhList — все видео тайтла у CVH. Его спрашивают и проверка вариантов,
// и сам поток, и кадры серий, поэтому из кеша.
func (p *Provider) cvhList(ctx context.Context, pub, aggr, mal string) (embeds.CVHPlaylist, error) {
	key := pub + "/" + aggr + "/" + mal
	if pl, ok := p.lists.Get(key); ok {
		return pl, nil
	}
	pl, err := p.cvh.Playlist(ctx, pub, aggr, mal)
	if err != nil {
		return embeds.CVHPlaylist{}, err
	}
	p.lists.Put(key, pl)
	return pl, nil
}

// keepPlayableCVH оставляет из вариантов CVH те, у которых у CVH есть
// видео этой серии. Озвучку кнопка называет в адресе (?dubbing=AnilibriaTV);
// подпись площадки («AniLibria») — запасное сравнение, как и в cvhStream.
// Озвучки в адресе нет — хватает любого видео серии. Варианты других
// плееров не трогаются.
func keepPlayableCVH(opts []embeds.Option, byID map[string]embed, pl embeds.CVHPlaylist,
	episode int, movie bool) []embeds.Option {
	out := make([]embeds.Option, 0, len(opts))
	for _, o := range opts {
		e := byID[o.ID]
		if e.ProviderID != "26" || cvhHas(pl, e, episode, movie) {
			out = append(out, o)
		}
	}
	return out
}

func cvhHas(pl embeds.CVHPlaylist, e embed, episode int, movie bool) bool {
	var voice string
	if u, err := url.Parse(embedsAbs(e.URL)); err == nil {
		voice = u.Query().Get("dubbing")
	}
	for _, it := range pl.Items {
		if !movie && it.Episode != episode {
			continue
		}
		if voice == "" || strings.EqualFold(it.VoiceStudio, voice) ||
			embeds.SameLabel(it.Voice(), voice) || embeds.SameLabel(it.Voice(), e.Dubbing) {
			return true
		}
	}
	return false
}

func videoPlayerAttrs(page string) map[string]string {
	i := strings.Index(page, "<video-player")
	if i < 0 {
		return map[string]string{}
	}
	j := strings.Index(page[i:], ">")
	if j < 0 {
		return map[string]string{}
	}
	return embeds.Attrs(page[i : i+j])
}

func embedsAbs(u string) string {
	if strings.HasPrefix(u, "//") {
		return "https:" + u
	}
	return u
}

func toSource(st embeds.Stream, opts []embeds.Option, chosen embeds.Option) dp.Source {
	variants := make([]dp.Variant, 0, len(opts))
	for _, o := range opts {
		variants = append(variants, dp.Variant{ID: o.ID, Title: o.Title, Player: o.Player})
	}
	rends := make([]dp.Rendition, 0, len(st.Heights))
	for _, h := range st.Heights {
		rends = append(rends, dp.Rendition{Height: h})
	}
	return dp.Source{
		Protocol:           st.Protocol,
		URL:                st.URL,
		Headers:            st.Headers,
		AllowedOrigins:     st.AllowedOrigins,
		ExpiresAt:          st.ExpiresAt,
		IPBound:            chosen.Player == "CVH",
		Passthrough:        true,
		DropOutsideOrigins: true,
		Variants:           variants,
		Variant:            chosen.ID,
		Renditions:         rends,
		Segments:           embeds.Segments(st.Skips),
	}
}

// EpisodeThumbnail — кадр серии из описания видео у CVH (по номеру MAL из
// плеера площадки). У тайтла без CVH кадров нет.
func (p *Provider) EpisodeThumbnail(ctx context.Context, ref kernel.ProviderRef, _, episode int) (string, error) {
	pg, err := p.page(ctx, ref.ItemID)
	if err != nil {
		return "", err
	}
	pi, err := p.player(ctx, pg.Slug)
	if err != nil {
		return "", err
	}
	if pi.MAL == "" {
		return "", fmt.Errorf("animego.me: у %s нет CVH: %w", pg.Slug, kernel.ErrNotFound)
	}
	pl, err := p.cvhList(ctx, cvhPub, "mali", pi.MAL)
	if err != nil {
		return "", err
	}
	return embeds.CVHThumbnail(ctx, p.cvh, pl, episode, pg.Movie)
}
