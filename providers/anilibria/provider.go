// Package anilibria — провайдер Анилибрии (AniLiberty).
//
// Сайты anilibria.tv, anilibria.top, aniliberty.top — витрины одного API,
// поэтому площадка одна, а адрес API — в настройке. В отличие от AnimeGO,
// видео у Анилибрии своё: HLS на её CDN, без подписи и без привязки к
// адресу, по ссылке на каждое качество.
//
// Устройство, сверенное 2026-10-03 (API v1, api.anilibria.app):
//   - каталог /anime/catalog/releases — ~1,9 тыс. релизов страницами по 50,
//     по умолчанию свежие сверху (fresh_at), поэтому обход «по курсору» —
//     до первой страницы старше курсора;
//   - релиз — один сезон (как у AnimeGO), у него номер MAL и Shikimori:
//     склейка с другими площадками идёт по MAL;
//   - карточка /anime/releases/{id} — серии: hls_480/720/1080, длина,
//     кадр, разметка опенинга и эндинга (opening/ending) — точная, с того
//     же файла;
//   - поиск /app/search/releases?query= — короткая выдача без серий;
//   - рекламы в плейлисте нет ни из Нидерландов, ни из России, хотя ссылка
//     несёт isWithVideoAds=1; CDN — cache(-rfn).libria.fun;
//   - API отвечает 403 «неизвестным» клиентам (python-urllib), браузерному
//     User-Agent — 200.
package anilibria

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// ProviderID — идентификатор в реестре и в external_refs.
const ProviderID = "anilibria"

// DefaultAPI — адрес API. Картинки отдаёт тот же хост.
const DefaultAPI = "https://api.anilibria.app/api/v1"

// pageSize — сколько релизов на странице каталога: больше API не даёт.
const pageSize = 50

// maxPages — потолок обхода: каталог — ~40 страниц, тысяча — уже ошибка
// пагинации, а не каталог.
const maxPages = 1000

// variantID — у Анилибрии одна озвучка, своя. Вариант нужен, чтобы плеер
// показал, кто озвучивает, и запомнил студию для других площадок.
const variantID = "anilibria"

// chromeUserAgent — браузерная подпись для CDN (см. Resolve): API её не
// требует, а сегменты без неё не отдаются.
const chromeUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) " +
	"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

type Provider struct {
	c      *embeds.Client
	api    string
	origin string

	releases *embeds.Cache[string, release]
}

// New: hc приходит снаружи — маршрут наружу выбирает композиционный корень.
// api — адрес API; пусто — DefaultAPI (зеркала меняются, код их не знает).
func New(hc *http.Client, api string) *Provider {
	if api == "" {
		api = DefaultAPI
	}
	api = strings.TrimRight(api, "/")
	c := embeds.NewClient(hc, 0)
	// API рассчитано на приложения и сайты с тысячами зрителей; пауза —
	// чтобы полный обход не шёл залпом, а не ради лимита.
	if u, err := url.Parse(api); err == nil {
		c.SetHostGap(u.Hostname(), 150*time.Millisecond)
	}
	origin := api
	if u, err := url.Parse(api); err == nil {
		origin = u.Scheme + "://" + u.Host
	}
	return &Provider{
		c: c, api: api, origin: origin,
		releases: embeds.NewCache[string, release](10*time.Minute, 2000),
	}
}

func (p *Provider) Describe(ctx context.Context) (dp.Descriptor, error) {
	var out []release
	if err := p.get(ctx, "/anime/releases/latest?limit=1", &out); err != nil {
		return dp.Descriptor{}, err
	}
	return dp.Descriptor{
		APIMajor:        dp.APIMajor,
		ProviderID:      ProviderID,
		ProviderVersion: "0.1.0",
		Name:            "Анилибрия",
		Capabilities:    []dp.Capability{dp.CapSearch, dp.CapSyncDelta, dp.CapHLS, dp.CapVariants, dp.CapVoices},
	}, nil
}

// get — JSON-ответ API.
func (p *Provider) get(ctx context.Context, path string, dst any) error {
	resp, err := p.c.Get(ctx, p.api+path, map[string]string{"Accept": "application/json"})
	if err != nil {
		return err
	}
	if resp.Status != http.StatusOK {
		return fmt.Errorf("anilibria: %s: HTTP %d: %w", path, resp.Status, statusKind(resp.Status))
	}
	switch d := dst.(type) {
	case *release:
		r, err := parseRelease(resp.Body)
		*d = r
		return err
	case *page:
		pg, err := parsePage(resp.Body)
		*d = pg
		return err
	case *[]release:
		rs, err := parseSearch(resp.Body)
		*d = rs
		return err
	}
	return fmt.Errorf("anilibria: тип ответа %T: %w", dst, kernel.ErrInvalidInput)
}

func statusKind(code int) error {
	switch code {
	case http.StatusNotFound, http.StatusGone:
		return kernel.ErrNotFound
	case http.StatusTooManyRequests:
		return kernel.ErrBusy
	}
	return kernel.ErrUnavailable
}

func errParse(what string) error {
	return fmt.Errorf("anilibria: %s не разобран: %w", what, kernel.ErrUnavailable)
}

func itemID(n int64) string { return strconv.FormatInt(n, 10) }

func (p *Provider) abs(s string) string { return absURL(p.origin, s) }

// release — карточка релиза с сериями. Хранится минуты: серии онгоинга
// добавляются, а ссылки на поток постоянные.
func (p *Provider) release(ctx context.Context, id string) (release, error) {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return release{}, fmt.Errorf("anilibria: релиз %q: %w", id, kernel.ErrInvalidInput)
	}
	if r, ok := p.releases.Get(id); ok {
		return r, nil
	}
	var r release
	if err := p.get(ctx, "/anime/releases/"+id, &r); err != nil {
		return release{}, err
	}
	p.releases.Put(id, r)
	return r, nil
}

func (p *Provider) Title(ctx context.Context, ref kernel.ProviderRef) (dp.Title, error) {
	r, err := p.release(ctx, ref.ItemID)
	if err != nil {
		return dp.Title{}, err
	}
	return r.toTitle(p.abs), nil
}

func (p *Provider) Search(ctx context.Context, query string, limit int) ([]dp.Title, error) {
	var found []release
	if err := p.get(ctx, "/app/search/releases?query="+url.QueryEscape(query), &found); err != nil {
		return nil, err
	}
	var out []dp.Title
	for _, r := range found {
		if limit > 0 && len(out) >= limit {
			break
		}
		out = append(out, r.toTitle(p.abs))
	}
	return out, nil
}

// Episodes — серии релиза. Длина — настоящая длина файла этой серии.
func (p *Provider) Episodes(ctx context.Context, ref kernel.ProviderRef) ([]dp.Episode, error) {
	r, err := p.release(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	if r.movie() {
		if len(r.Episodes) == 0 {
			return nil, nil
		}
		e := r.Episodes[0]
		return []dp.Episode{{Ref: ref, SeasonNo: 0, EpisodeNo: 1, DurationSec: e.Duration,
			Thumbnail: p.abs(e.Preview.best())}}, nil
	}
	out := make([]dp.Episode, 0, len(r.Episodes))
	seen := map[int]bool{}
	for _, e := range r.Episodes {
		n, ok := e.number()
		if !ok || seen[n] || !e.playable() {
			continue
		}
		seen[n] = true
		out = append(out, dp.Episode{
			Ref: ref, SeasonNo: 1, EpisodeNo: n, Title: strings.Trim(e.Name, " «»"),
			DurationSec: e.Duration, Thumbnail: p.abs(e.Preview.best()),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EpisodeNo < out[j].EpisodeNo })
	return out, nil
}

func (e episode) playable() bool { return e.HLS480 != "" || e.HLS720 != "" || e.HLS1080 != "" }

// ChangedSince — релизы, обновлённые после since; since нулевое — весь
// каталог. Каталог отсортирован по свежести, поэтому обход «по курсору»
// кончается на первом релизе старше курсора.
func (p *Provider) ChangedSince(ctx context.Context, since time.Time, fn func(dp.Title) error) error {
	for n := 1; n <= maxPages; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var pg page
		q := url.Values{"page": {strconv.Itoa(n)}, "limit": {strconv.Itoa(pageSize)},
			"f[sorting]": {"FRESH_AT_DESC"}}
		if err := p.get(ctx, "/anime/catalog/releases?"+q.Encode(), &pg); err != nil {
			return err
		}
		for _, r := range pg.Data {
			if !since.IsZero() && !r.FreshAt.IsZero() && r.FreshAt.Before(since) {
				return nil
			}
			if err := fn(r.toTitle(p.abs)); err != nil {
				return err
			}
		}
		if len(pg.Data) == 0 || n >= pg.Meta.Pagination.TotalPages {
			return nil
		}
	}
	return nil
}

// Resolve — поток серии в лучшем качестве, какое сыграет клиент. Ссылки
// по качествам — отдельные плейлисты, поэтому качество выбирается здесь.
func (p *Provider) Resolve(ctx context.Context, req dp.ResolveRequest) (dp.Source, error) {
	r, err := p.release(ctx, req.Ref.ItemID)
	if err != nil {
		return dp.Source{}, err
	}
	e, ok := pick(r, req.Episode)
	if !ok {
		return dp.Source{}, fmt.Errorf("anilibria: %s e%d: %w", req.Ref.ItemID, req.Episode, kernel.ErrNotFound)
	}
	byHeight := map[int]string{480: e.HLS480, 720: e.HLS720, 1080: e.HLS1080}
	var heights []int
	for _, h := range []int{1080, 720, 480} {
		if byHeight[h] != "" {
			heights = append(heights, h)
		}
	}
	if len(heights) == 0 {
		return dp.Source{}, fmt.Errorf("anilibria: %s e%d: потока нет: %w", req.Ref.ItemID, req.Episode, kernel.ErrNotFound)
	}
	best := heights[len(heights)-1]
	for _, h := range heights {
		if req.Client.MaxHeight <= 0 || h <= req.Client.MaxHeight {
			best = h
			break
		}
	}
	u := p.abs(byHeight[best])
	rends := make([]dp.Rendition, 0, len(heights))
	for _, h := range heights {
		rends = append(rends, dp.Rendition{Height: h})
	}
	return dp.Source{
		Protocol: "HLS",
		URL:      u,
		// Сегменты CDN отдаёт только с браузерным User-Agent: без него
		// (дефолт Go) или с пустым — 404/500, сверено 2026-11-23. Раньше
		// CDN ничего не требовал. UA — Chrome той же мажорной версии, что
		// отпечаток egress-клиента (HelloChrome_120).
		Headers:        map[string]string{"User-Agent": chromeUserAgent},
		AllowedOrigins: []string{embeds.OriginOf(u)},
		// Ссылка постоянная, срок — лишь повод тикету обновиться.
		ExpiresAt:   time.Now().Add(6 * time.Hour),
		Passthrough: true,
		// Ссылка просит рекламу (isWithVideoAds=1), хотя её не вклеивают;
		// если начнут — с чужого домена она вырежется, а не сорвёт поток.
		DropOutsideOrigins: true,
		Variants:           []dp.Variant{{ID: variantID, Title: "AniLibria", Player: "Анилибрия"}},
		Variant:            variantID,
		Renditions:         rends,
		Segments:           e.segments(),
	}, nil
}

// Voices — озвучка у площадки одна, своя; в общем списке она сходится с
// AniLibria у Kodik и CVH (ADR-0011). Серия без потока — не озвучка.
func (p *Provider) Voices(ctx context.Context, ref kernel.ProviderRef, _, episode int) ([]dp.Voice, error) {
	r, err := p.release(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	e, ok := pick(r, episode)
	if !ok || e.HLS480 == "" && e.HLS720 == "" && e.HLS1080 == "" {
		return nil, fmt.Errorf("anilibria: %s e%d: %w", ref.ItemID, episode, kernel.ErrNotFound)
	}
	return []dp.Voice{{Title: "AniLibria", Variant: variantID, Player: "Анилибрия"}}, nil
}

// pick — серия по номеру; у фильма — единственная.
func pick(r release, n int) (episode, bool) {
	if r.movie() {
		if len(r.Episodes) > 0 {
			return r.Episodes[0], true
		}
		return episode{}, false
	}
	for _, e := range r.Episodes {
		if k, ok := e.number(); ok && k == n {
			return e, true
		}
	}
	return episode{}, false
}
