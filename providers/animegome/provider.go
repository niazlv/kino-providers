// Package animegome — провайдер площадки animego.me.
//
// Оригинальный AnimeGO (Symfony), не путать с animego.fr: каталоги разные.
// Метаданные — в JSON-LD страницы тайтла, серии и плееры — в JSON-ответах
// плеера (/player/{id}, /player/videos/{episode}). Видео площадка не хранит:
// у каждой серии кнопки чужих плееров — CVH, AniBoom, Kodik, Sibnet, — и
// поток добывается через них (пакет embeds).
//
// Устройство, сверенное 2026-09-16:
//   - каждый сезон, фильм, OVA — отдельная страница; адрес «slug-номер»,
//     и с чужим slug страница отвечает 404, а плеер знает только номер;
//   - внешних идентификаторов на странице нет, номер MyAnimeList виден в
//     адресе плеера CVH;
//   - карта сайта обновляется раз в сутки и несёт lastmod — по ней и идёт
//     обход «по курсору»;
//   - Kodik отвечает только российскому адресу, CVH подписывает ссылку под
//     адрес резолва; рекламы в самих потоках нет.
package animegome

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// ProviderID — идентификатор в реестре и в external_refs.
const ProviderID = "animego_me"

const base = "https://animego.me"

// cvhPub — номер animego.me у CDNVideoHub (из iframe плеера). Нужен для
// кадров серий: ради них открывать iframe на каждую серию незачем.
const cvhPub = "747"

type Provider struct {
	c     *embeds.Client
	kodik *embeds.Kodik
	cvh   *embeds.CVH

	pages   *embeds.Cache[string, titlePage]
	players *embeds.Cache[string, playerInfo]
	videos  *embeds.Cache[string, []embed]
	lists   *embeds.Cache[string, embeds.CVHPlaylist]
}

// playerInfo — всё, что даёт /player/{id}: серии, плееры первой серии
// (у фильма — единственные) и номер MAL.
type playerInfo struct {
	Episodes []episode
	Embeds   []embed
	MAL      string
}

// New: hc приходит снаружи — маршрут наружу выбирает композиционный корень.
func New(hc *http.Client) *Provider {
	c := embeds.NewClient(hc, 400*time.Millisecond)
	return &Provider{
		c: c, kodik: embeds.NewKodik(c), cvh: embeds.NewCVH(c),
		pages:   embeds.NewCache[string, titlePage](15*time.Minute, 2000),
		players: embeds.NewCache[string, playerInfo](10*time.Minute, 1000),
		videos:  embeds.NewCache[string, []embed](10*time.Minute, 2000),
		lists:   embeds.NewCache[string, embeds.CVHPlaylist](10*time.Minute, 500),
	}
}

func (p *Provider) Describe(ctx context.Context) (dp.Descriptor, error) {
	resp, err := p.c.Get(ctx, base+"/", map[string]string{"Accept": "text/html"})
	if err != nil {
		return dp.Descriptor{}, err
	}
	if resp.Status != 200 {
		return dp.Descriptor{}, fmt.Errorf("animego.me: главная HTTP %d: %w", resp.Status, kernel.ErrUnavailable)
	}
	return dp.Descriptor{
		APIMajor:        dp.APIMajor,
		ProviderID:      ProviderID,
		ProviderVersion: "0.1.0",
		Name:            "AnimeGO.me",
		Capabilities: []dp.Capability{
			dp.CapSearch, dp.CapSyncDelta, dp.CapHLS, dp.CapProgressive, dp.CapVariants, dp.CapThumbnails,
			dp.CapVoices,
		},
	}, nil
}

// xhr — заголовки запросов плеера: без X-Requested-With площадка отвечает
// 404, а censored=yes — то, что ставит «мне есть 18».
func xhr(referer string) map[string]string {
	return map[string]string{
		"X-Requested-With": "XMLHttpRequest",
		"Accept":           "application/json",
		"Referer":          referer,
		"Cookie":           "censored=yes",
	}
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

func (p *Provider) page(ctx context.Context, slug string) (titlePage, error) {
	if pg, ok := p.pages.Get(slug); ok {
		return pg, nil
	}
	resp, err := p.c.Get(ctx, base+"/anime/"+url.PathEscape(slug), map[string]string{
		"Accept": "text/html", "Cookie": "censored=yes",
	})
	if err != nil {
		return titlePage{}, err
	}
	if resp.Status != 200 {
		return titlePage{}, fmt.Errorf("animego.me: тайтл %s: HTTP %d: %w", slug, resp.Status, statusKind(resp.Status))
	}
	pg, ok := parseTitlePage(slug, resp.Text())
	if !ok {
		return titlePage{}, fmt.Errorf("animego.me: тайтл %s не разобран: %w", slug, kernel.ErrNotFound)
	}
	p.pages.Put(slug, pg)
	return pg, nil
}

// ajax — JSON-ответ плеера: {status, data:{...}}.
func (p *Provider) ajax(ctx context.Context, path, referer string, dst any) error {
	resp, err := p.c.Get(ctx, base+path, xhr(referer))
	if err != nil {
		return err
	}
	if resp.Status != 200 {
		return fmt.Errorf("animego.me: %s: HTTP %d: %w", path, resp.Status, statusKind(resp.Status))
	}
	var env struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &env); err != nil || env.Status != "success" {
		return fmt.Errorf("animego.me: %s: ответ не разобран: %w", path, kernel.ErrUnavailable)
	}
	return json.Unmarshal(env.Data, dst)
}

func (p *Provider) player(ctx context.Context, slug string) (playerInfo, error) {
	if pi, ok := p.players.Get(slug); ok {
		return pi, nil
	}
	id := idOf(slug)
	ref := base + "/anime/" + slug
	var first struct {
		Content string `json:"content"`
	}
	if err := p.ajax(ctx, "/player/"+id, ref, &first); err != nil {
		return playerInfo{}, err
	}
	eps, total := parseEpisodes(first.Content)
	pi := playerInfo{Episodes: eps, Embeds: parseEmbeds(first.Content)}
	pi.MAL = malOf(pi.Embeds)
	// Серии страницами по сто; первая уже есть.
	for page := 1; len(pi.Episodes) < total && page < 50; page++ {
		var more struct {
			Content string `json:"content"`
		}
		if err := p.ajax(ctx, fmt.Sprintf("/player/%s/episodes?page=%d", id, page), ref, &more); err != nil {
			break
		}
		next, _ := parseEpisodes(more.Content)
		if len(next) == 0 {
			break
		}
		pi.Episodes = append(pi.Episodes, next...)
	}
	p.players.Put(slug, pi)
	return pi, nil
}

func (p *Provider) Title(ctx context.Context, ref kernel.ProviderRef) (dp.Title, error) {
	pg, err := p.page(ctx, ref.ItemID)
	if err != nil {
		return dp.Title{}, err
	}
	t := toTitle(pg)
	// Номер MAL — только у плеера. Без него склейка обходится названиями,
	// поэтому отказ плеера тайтл не роняет.
	if pi, err := p.player(ctx, pg.Slug); err == nil {
		t.MAL = pi.MAL
	}
	return t, nil
}

func toTitle(pg titlePage) dp.Title {
	kind := "series"
	if pg.Movie {
		kind = "movie"
	}
	title := pg.Title
	if pg.Original != "" && !strings.EqualFold(pg.Original, pg.Title) {
		title = pg.Title + " / " + pg.Original
	}
	return dp.Title{
		Ref:       kernel.ProviderRef{ProviderID: ProviderID, ItemID: pg.Slug},
		Kind:      kind,
		Title:     title,
		Original:  pg.Original,
		AltTitles: pg.AltTitles,
		SeasonNo:  pg.seasonNo(),
		Year:      pg.Year,
		Plot:      pg.Plot,
		Genres:    append([]string{"Аниме"}, pg.Genres...),
		Poster:    pg.Poster,
		Finished:  pg.finished(),
	}
}

func (p *Provider) Search(ctx context.Context, query string, limit int) ([]dp.Title, error) {
	if limit <= 0 || limit > 6 {
		// Выдача площадки — шесть карточек; за каждой нужна страница.
		limit = 6
	}
	var res struct {
		Content string `json:"content"`
	}
	q := url.Values{"q": {query}, "navbar": {"1"}}
	if err := p.ajax(ctx, "/search/all?"+q.Encode(), base+"/", &res); err != nil {
		return nil, err
	}
	var out []dp.Title
	seen := map[string]bool{}
	for _, m := range animeURLRe.FindAllStringSubmatch(res.Content, -1) {
		slug := m[1]
		if seen[slug] || len(out) >= limit {
			continue
		}
		seen[slug] = true
		t, err := p.Title(ctx, kernel.ProviderRef{ProviderID: ProviderID, ItemID: slug})
		if err != nil {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

var sitemapRe = regexp.MustCompile(`(?s)<url>\s*<loc>https://animego\.me/anime/([a-z0-9-]+-\d+)</loc>\s*<lastmod>([^<]+)</lastmod>`)

type sitemapEntry struct {
	Slug    string
	Lastmod time.Time
}

func parseSitemap(xml string) []sitemapEntry {
	var out []sitemapEntry
	for _, m := range sitemapRe.FindAllStringSubmatch(xml, -1) {
		t, _ := time.Parse(time.RFC3339, strings.TrimSpace(m[2]))
		out = append(out, sitemapEntry{Slug: m[1], Lastmod: t})
	}
	return out
}

// ChangedSince обходит тайтлы по карте сайта: у неё есть lastmod, и
// изменение серии или озвучки его сдвигает. Карта пересобирается раз в
// сутки, поэтому курсор отступает на сутки назад — лишний раз перечитать
// дешевле, чем пропустить.
func (p *Provider) ChangedSince(ctx context.Context, since time.Time, fn func(dp.Title) error) error {
	resp, err := p.c.Get(ctx, base+"/sitemap.anime.xml", nil)
	if err != nil {
		return err
	}
	if resp.Status != 200 {
		return fmt.Errorf("animego.me: карта сайта HTTP %d: %w", resp.Status, statusKind(resp.Status))
	}
	cutoff := since.Add(-24 * time.Hour)
	for _, e := range parseSitemap(resp.Text()) {
		if !since.IsZero() && !e.Lastmod.IsZero() && e.Lastmod.Before(cutoff) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !since.IsZero() {
			// Тайтл изменился — сохранённые ответы о нём устарели.
			p.pages.Delete(e.Slug)
			p.players.Delete(e.Slug)
		}
		t, err := p.Title(ctx, kernel.ProviderRef{ProviderID: ProviderID, ItemID: e.Slug})
		if err != nil {
			continue
		}
		if !e.Lastmod.IsZero() {
			t.UpdatedAt = e.Lastmod
		}
		if err := fn(t); err != nil {
			return err
		}
	}
	return nil
}
