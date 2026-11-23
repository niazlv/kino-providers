package animegofr

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// Ранги плееров: CVH отдаёт до 1080p и суточную ссылку, Kodik — 720p.
const (
	rankCVH   = 1
	rankKodik = 3
)

// Episodes — серии тайтла в нумерации площадки: у сериала сезон 1 (страница
// и есть один сезон), у фильма — единственная «серия» 0/1.
//
// Список берётся у CVH (он же отдаёт озвучки), а без него — у Kodik; если
// нет ни того ни другого, остаётся счётчик вышедших серий со страницы.
// Длительность — одна на страницу, в минутах: у серий она лишь оценка.
func (p *Provider) Episodes(ctx context.Context, ref kernel.ProviderRef) ([]dp.Episode, error) {
	pg, err := p.page(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	dur := pg.Minutes * 60
	if pg.movie() {
		return []dp.Episode{{Ref: ref, SeasonNo: 0, EpisodeNo: 1, DurationSec: dur, DurationApprox: true}}, nil
	}

	nums := map[int]bool{}
	if pl, err := p.playlist(ctx, pg); err == nil {
		for _, it := range pl.Items {
			if it.Episode > 0 {
				nums[it.Episode] = true
			}
		}
	}
	if len(nums) == 0 {
		if kp, err := p.kodikPage(ctx, pg); err == nil {
			for _, e := range mainSeason(kp.Episodes) {
				nums[e.Number] = true
			}
		}
	}
	if len(nums) == 0 {
		for n := 1; n <= pg.Aired; n++ {
			nums[n] = true
		}
	}
	out := make([]dp.Episode, 0, len(nums))
	for n := range nums {
		out = append(out, dp.Episode{Ref: ref, SeasonNo: 1, EpisodeNo: n, DurationSec: dur, DurationApprox: true})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EpisodeNo < out[j].EpisodeNo })
	return out, nil
}

// mainSeason — серии основного сезона у Kodik: спешлы (сезон 0) в
// нумерацию сериала не входят.
func mainSeason(eps []embeds.KodikEpisode) []embeds.KodikEpisode {
	counts := map[int]int{}
	for _, e := range eps {
		if e.Season > 0 {
			counts[e.Season]++
		}
	}
	best, n := 0, -1
	for s, c := range counts {
		if c > n || c == n && s < best {
			best, n = s, c
		}
	}
	var out []embeds.KodikEpisode
	for _, e := range eps {
		if e.Season == best {
			out = append(out, e)
		}
	}
	return out
}

func (p *Provider) playlist(ctx context.Context, pg titlePage) (embeds.CVHPlaylist, error) {
	if pg.MAL == "" {
		return embeds.CVHPlaylist{}, fmt.Errorf("animego.fr: у тайтла %s нет CVH: %w", pg.ID, kernel.ErrNotFound)
	}
	if pl, ok := p.playlists.Get(pg.MAL); ok {
		return pl, nil
	}
	pub := pg.CVHPub
	if pub == "" {
		pub = cvhPub
	}
	pl, err := p.cvh.Playlist(ctx, pub, "mali", pg.MAL)
	if err != nil {
		return embeds.CVHPlaylist{}, err
	}
	p.playlists.Put(pg.MAL, pl)
	return pl, nil
}

func (p *Provider) kodikPage(ctx context.Context, pg titlePage) (embeds.KodikPage, error) {
	if pg.KodikIframe == "" {
		return embeds.KodikPage{}, fmt.Errorf("animego.fr: у тайтла %s нет Kodik: %w", pg.ID, kernel.ErrNotFound)
	}
	return p.kodikCached(ctx, pg.KodikIframe, func() (embeds.KodikPage, error) {
		return p.kodik.Page(ctx, pg.KodikIframe, base+"/")
	})
}

func (p *Provider) kodikCached(ctx context.Context, key string, load func() (embeds.KodikPage, error)) (embeds.KodikPage, error) {
	if kp, ok := p.kodikPg.Get(key); ok {
		return kp, nil
	}
	// Отказ тоже запоминается: тайтл, запрещённый у Kodik (такие есть и для
	// российского адреса), иначе спрашивался бы на каждом тикете.
	if err, ok := p.kodikErr.Get(key); ok {
		return embeds.KodikPage{}, err
	}
	kp, err := load()
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			p.kodikErr.Put(key, err)
		}
		return embeds.KodikPage{}, err
	}
	p.kodikPg.Put(key, kp)
	return kp, nil
}

// Resolve выдаёт поток серии в выбранной озвучке.
//
// Озвучка у площадки — не дорожка в HLS, а отдельный плеер и поток, поэтому
// варианты перечисляются здесь и выбор делается резолвом. Без явного выбора
// пробуются по порядку (озвучка раньше субтитров, CVH раньше Kodik): серии
// может не оказаться у первой, и это не повод отказывать.
func (p *Provider) Resolve(ctx context.Context, req dp.ResolveRequest) (dp.Source, error) {
	pg, err := p.page(ctx, req.Ref.ItemID)
	if err != nil {
		return dp.Source{}, err
	}
	opts, err := p.options(ctx, pg, req.Episode)
	if err != nil {
		return dp.Source{}, err
	}
	order := embeds.Order(opts, req.Variant, req.VariantLabel)
	if len(order) == 0 {
		return dp.Source{}, fmt.Errorf("animego.fr: %s e%d: вариант %q: %w", pg.ID, req.Episode, req.Variant, kernel.ErrNotFound)
	}

	var lastErr error
	for i, o := range order {
		if i >= 4 {
			break
		}
		st, err := p.stream(ctx, pg, o, req)
		if err != nil {
			lastErr = err
			if req.Variant != "" {
				break
			}
			continue
		}
		return toSource(st, opts, o), nil
	}
	return dp.Source{}, fmt.Errorf("animego.fr: %s e%d: %w", pg.ID, req.Episode, lastErr)
}

// Voices — озвучки серии без выдачи потока: список CVH и страница Kodik —
// то, что резолв всё равно спрашивает первым и держит в кеше.
func (p *Provider) Voices(ctx context.Context, ref kernel.ProviderRef, _, episode int) ([]dp.Voice, error) {
	pg, err := p.page(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	opts, err := p.options(ctx, pg, episode)
	if err != nil {
		return nil, err
	}
	out := make([]dp.Voice, 0, len(opts))
	for _, o := range opts {
		out = append(out, dp.Voice{Title: o.Title, Variant: o.ID, Player: o.Player})
	}
	return out, nil
}

// options — какие озвучки есть у этой серии.
//
// CVH и Kodik — разные хосты со своими паузами, поэтому спрашиваются
// параллельно: первый тикет иначе ждал бы их по очереди.
func (p *Provider) options(ctx context.Context, pg titlePage, episode int) ([]embeds.Option, error) {
	var (
		pl    embeds.CVHPlaylist
		plErr error
		kp    embeds.KodikPage
		kpErr error
		wg    sync.WaitGroup
	)
	wg.Add(2)
	go func() { defer wg.Done(); pl, plErr = p.playlist(ctx, pg) }()
	go func() { defer wg.Done(); kp, kpErr = p.kodikPage(ctx, pg) }()
	wg.Wait()

	var opts []embeds.Option
	var errs []error
	if plErr == nil {
		seen := map[string]bool{}
		for _, it := range pl.Items {
			if !pg.movie() && it.Episode != episode {
				continue
			}
			v := it.Voice()
			if seen[v] {
				continue
			}
			seen[v] = true
			opts = append(opts, embeds.Option{ID: "cvh:" + v, Title: v, Player: "CVH", Rank: rankCVH})
		}
	} else if !errors.Is(plErr, kernel.ErrNotFound) {
		errs = append(errs, plErr)
	}

	if kpErr == nil {
		for _, tr := range kp.Translations {
			if !pg.movie() && !covers(tr, episode, kp) {
				continue
			}
			opts = append(opts, embeds.Option{ID: "kodik:" + tr.ID, Title: tr.Title, Player: "Kodik", Rank: rankKodik})
		}
	} else if !errors.Is(kpErr, kernel.ErrNotFound) {
		// Kodik из-за границы отвечает «запрещено в стране» — это
		// ошибка маршрута, и её надо видеть, если других вариантов нет.
		errs = append(errs, kpErr)
	}

	if len(opts) == 0 {
		if len(errs) > 0 {
			return nil, errors.Join(errs...)
		}
		return nil, fmt.Errorf("animego.fr: у серии %d нет озвучек: %w", episode, kernel.ErrNotFound)
	}
	return opts, nil
}

var rangeRe = regexp.MustCompile(`^\s*(\d+)\s*(?:-\s*(\d+))?\s*$`)

// covers — есть ли у озвучки Kodik эта серия. Точный ответ дал бы только
// iframe озвучки; атрибут «1069-1178» или «11» даёт его без запроса.
func covers(tr embeds.KodikTranslation, episode int, kp embeds.KodikPage) bool {
	if tr.Selected {
		for _, e := range mainSeason(kp.Episodes) {
			if e.Number == episode && !e.Other {
				return true
			}
		}
	}
	m := rangeRe.FindStringSubmatch(tr.EpisodeCount)
	if m == nil {
		return true // не сказано — пусть решит резолв
	}
	a, _ := strconv.Atoi(m[1])
	if m[2] == "" {
		return episode >= 1 && episode <= a
	}
	b, _ := strconv.Atoi(m[2])
	return episode >= a && episode <= b
}

func (p *Provider) stream(ctx context.Context, pg titlePage, o embeds.Option, req dp.ResolveRequest) (embeds.Stream, error) {
	switch {
	case strings.HasPrefix(o.ID, "cvh:"):
		voice := strings.TrimPrefix(o.ID, "cvh:")
		pl, err := p.playlist(ctx, pg)
		if err != nil {
			return embeds.Stream{}, err
		}
		for _, it := range pl.Items {
			if it.Voice() == voice && (pg.movie() || it.Episode == req.Episode) {
				v, err := p.cvh.Video(ctx, it.VKID)
				if err != nil {
					return embeds.Stream{}, err
				}
				return v.Stream, nil
			}
		}
		return embeds.Stream{}, fmt.Errorf("cvh: %s e%d: %w", voice, req.Episode, kernel.ErrNotFound)

	case strings.HasPrefix(o.ID, "kodik:"):
		tr, kp, err := p.kodikTranslation(ctx, pg, strings.TrimPrefix(o.ID, "kodik:"))
		if err != nil {
			return embeds.Stream{}, err
		}
		if pg.movie() || len(kp.Episodes) == 0 {
			return p.kodik.Stream(ctx, kp, kp.VType, kp.VID, kp.VHash, req.Client.MaxHeight)
		}
		for _, e := range mainSeason(kp.Episodes) {
			if e.Number == req.Episode && !e.Other {
				return p.kodik.Stream(ctx, kp, "seria", e.ID, e.Hash, req.Client.MaxHeight)
			}
		}
		return embeds.Stream{}, fmt.Errorf("kodik: %s e%d: %w", tr.Title, req.Episode, kernel.ErrNotFound)
	}
	return embeds.Stream{}, fmt.Errorf("animego.fr: вариант %q: %w", o.ID, kernel.ErrInvalidInput)
}

// kodikTranslation — озвучка Kodik и её собственная страница.
//
// Страница одной озвучки: у «смешанной» недостающие серии добиты чужой
// озвучкой, и выбранная студия молча подменилась бы.
func (p *Provider) kodikTranslation(ctx context.Context, pg titlePage, trID string) (embeds.KodikTranslation, embeds.KodikPage, error) {
	base0, err := p.kodikPage(ctx, pg)
	if err != nil {
		return embeds.KodikTranslation{}, embeds.KodikPage{}, err
	}
	var tr *embeds.KodikTranslation
	for i := range base0.Translations {
		if base0.Translations[i].ID == trID {
			tr = &base0.Translations[i]
		}
	}
	if tr == nil {
		return embeds.KodikTranslation{}, embeds.KodikPage{}, fmt.Errorf("kodik: озвучки %s нет: %w", trID, kernel.ErrNotFound)
	}
	kp, err := p.kodikCached(ctx, "tr:"+tr.MediaType+"/"+tr.MediaID+"/"+tr.ID, func() (embeds.KodikPage, error) {
		return p.kodik.TranslationPage(ctx, kodikOrigin, *tr, base+"/")
	})
	return *tr, kp, err
}

// Segments — разметка пропуска серии (CapSegments).
//
// Kodik размечает каждую серию отдельно, и разметка лежит только на
// странице самой серии. Резолв её не ждёт: страница весит под мегабайт,
// и первый кадр задержался бы на секунду ради кнопки, нужной позже. У CVH
// разметки нет вовсе.
func (p *Provider) Segments(ctx context.Context, req dp.ResolveRequest) ([]dp.Segment, error) {
	trID, ok := strings.CutPrefix(req.Variant, "kodik:")
	if !ok {
		return nil, fmt.Errorf("animego.fr: у варианта %q разметки нет: %w", req.Variant, kernel.ErrNotFound)
	}
	pg, err := p.page(ctx, req.Ref.ItemID)
	if err != nil {
		return nil, err
	}
	tr, kp, err := p.kodikTranslation(ctx, pg, trID)
	if err != nil {
		return nil, err
	}
	if pg.movie() || len(kp.Episodes) == 0 {
		return embeds.Segments(kp.Skips), nil
	}
	for _, e := range mainSeason(kp.Episodes) {
		if e.Number != req.Episode || e.Other {
			continue
		}
		if e.ID == kp.VID && e.Hash == kp.VHash {
			return embeds.Segments(kp.Skips), nil
		}
		sp, err := p.kodik.Seria(ctx, kodikOrigin, e.ID, e.Hash, tr.ID, base+"/")
		if err != nil {
			return nil, err
		}
		return embeds.Segments(sp.Skips), nil
	}
	return nil, fmt.Errorf("kodik: %s e%d: %w", tr.Title, req.Episode, kernel.ErrNotFound)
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
		Protocol:       st.Protocol,
		URL:            st.URL,
		Headers:        st.Headers,
		AllowedOrigins: st.AllowedOrigins,
		ExpiresAt:      st.ExpiresAt,
		// CVH подписывает ссылку под адрес резолва; шлюз и так идёт тем же
		// маршрутом, но флаг честно говорит, что иначе нельзя.
		IPBound:     chosen.Player == "CVH",
		Passthrough: true,
		// Рекламы внутри потоков у этих плееров нет (сверено), но вклейка
		// с чужого домена — известный приём: вырезаем, а не отдаём отказ.
		DropOutsideOrigins: true,
		Variants:           variants,
		Variant:            chosen.ID,
		Renditions:         rends,
		Segments:           embeds.Segments(st.Skips),
	}
}

// EpisodeThumbnail — кадр серии из описания видео у CVH: площадка своих
// кадров не показывает, а у CVH он есть у каждого видео (сверено: ссылка
// живёт часами и открывается без заголовков).
func (p *Provider) EpisodeThumbnail(ctx context.Context, ref kernel.ProviderRef, _, episode int) (string, error) {
	pg, err := p.page(ctx, ref.ItemID)
	if err != nil {
		return "", err
	}
	pl, err := p.playlist(ctx, pg)
	if err != nil {
		return "", err
	}
	return embeds.CVHThumbnail(ctx, p.cvh, pl, episode, pg.movie())
}
