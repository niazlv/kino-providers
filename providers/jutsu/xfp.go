package jutsu

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	"github.com/niazleushkin/kino/providers/embeds"
)

// xfp — движок jut-su.net и jutsu.tv (сверено 2026-10-03).
//
// Страница тайтла — DLE с собственной вёрсткой у каждого сайта, но поля те
// же: заголовок с маркером сезона, оригинальное название, список «Ключ:
// значение». Плееров на странице нет: скрипт вставляет iframe-посредник, а
// тот спрашивает /engine/ajax/controller.php?mod=player&id=N&slot=K — ответ
// JSON: CVH (номер MAL и номер площадки у CDNVideoHub), Kodik (адрес
// iframe) или чужой плеер (Parlorate), который мы не разбираем.
//
// Плееры отдаются только российскому адресу: из-за границы во всех слотах
// трейлер с YouTube или VK. Это не поломка площадки, а маршрут.
type xfp struct {
	p     *Provider
	base  string
	pages *embeds.Cache[string, titlePage]
	marks markers
}

func newXFP(id, name, base string, hc *http.Client) *Provider {
	c := embeds.NewClient(hc, 400*time.Millisecond)
	p := newProvider(id, name, base, c)
	p.eng = &xfp{p: p, base: base, pages: embeds.NewCache[string, titlePage](15*time.Minute, 2000)}
	return p
}

// errGeoHidden — площадка показала вместо плееров трейлеры: так она отвечает
// зарубежному адресу. Ошибка маршрута, а не отсутствие серии.
var errGeoHidden = fmt.Errorf("плееры скрыты от зарубежного адреса, нужен российский маршрут: %w", kernel.ErrUnavailable)

func (x *xfp) page(ctx context.Context, id string) (titlePage, error) {
	if pg, ok := x.pages.Get(id); ok {
		return pg, nil
	}
	// Адрес с любым хвостом площадка перенаправляет на каноничный.
	resp, err := x.p.c.Get(ctx, x.base+"/index.php?newsid="+url.QueryEscape(id), map[string]string{"Accept": "text/html"})
	if err != nil {
		return titlePage{}, err
	}
	if resp.Status != 200 {
		return titlePage{}, fmt.Errorf("%s: тайтл %s: HTTP %d: %w", x.p.name, id, resp.Status, statusKind(resp.Status))
	}
	pg, slots, ok := parseXFPPage(resp.Text(), x.base)
	if !ok {
		return titlePage{}, fmt.Errorf("%s: тайтл %s не разобран: %w", x.p.name, id, kernel.ErrNotFound)
	}
	pg.URL = resp.URL.String()
	// Номер MAL есть только у плеера CVH, а без него склейка шла бы по
	// названиям — поэтому слоты спрашиваются вместе со страницей.
	if err := x.fillPlayers(ctx, &pg, slots); err != nil {
		return titlePage{}, err
	}
	x.pages.Put(id, pg)
	return pg, nil
}

// xfpSlot — ответ посредника про один слот плеера.
type xfpSlot struct {
	Status bool `json:"status"`
	Data   struct {
		Name       string `json:"name"`
		Kind       string `json:"kind"`
		Src        string `json:"src"`
		TitleID    string `json:"title_id"`
		PubID      string `json:"pub_id"`
		Aggregator string `json:"aggregator"`
	} `json:"data"`
}

func (x *xfp) fillPlayers(ctx context.Context, pg *titlePage, slots int) error {
	trailers := 0
	for i := 0; i < slots; i++ {
		u := fmt.Sprintf("%s/engine/ajax/controller.php?mod=player&id=%s&slot=%d", x.base, url.QueryEscape(pg.ID), i)
		resp, err := x.p.c.Get(ctx, u, map[string]string{
			"Accept": "application/json", "Referer": x.base + "/engine/ajax/controller.php?mod=xfp",
		})
		if err != nil {
			return err
		}
		if resp.Status == http.StatusNotFound {
			continue
		}
		if resp.Status != 200 {
			return fmt.Errorf("%s: плеер %s/%d: HTTP %d: %w", x.p.name, pg.ID, i, resp.Status, statusKind(resp.Status))
		}
		applySlot(pg, resp.Body, &trailers)
	}
	if slots > 0 && trailers == slots {
		pg.geoHidden = true
	}
	return nil
}

// applySlot разбирает ответ слота в поля страницы; trailers считает слоты,
// где площадка показала трейлер вместо плеера.
func applySlot(pg *titlePage, body []byte, trailers *int) {
	var s xfpSlot
	if json.Unmarshal(body, &s) != nil || !s.Status {
		return
	}
	d := s.Data
	switch {
	case d.Kind == "cvh":
		// aggregator mali — номер MAL; другой агрегатор (kp) платформе как
		// номер MAL не годится.
		if d.Aggregator == "mali" && d.TitleID != "" {
			pg.MAL = d.TitleID
		}
		pg.CVHPub = d.PubID
	case strings.Contains(d.Src, "kodik"):
		pg.Kodik = httpsURL(d.Src)
		// Вид пишет сама площадка («Тип: Фильм»); одиночное видео у Kodik
		// — фильм, только если это видно и по названию (см. movieByName).
		if strings.Contains(d.Src, "/video/") && movieByName(pg.Title, pg.Original) {
			pg.Movie = true
		}
	case strings.EqualFold(d.Name, "Трейлер") || strings.Contains(d.Src, "youtube") || strings.Contains(d.Src, "vkvideo"):
		*trailers++
	}
}

var (
	xfpIDRe       = regexp.MustCompile(`data-player-anime-id="(\d+)"`)
	xfpSlotRe     = regexp.MustCompile(`data-player-slot="\d+"`)
	h1Re          = regexp.MustCompile(`(?s)<h1[^>]*>(.*?)</h1>`)
	xfpOrigRe     = regexp.MustCompile(`class="[^"]*__original">([^<]*)<`)
	xfpPosterRe   = regexp.MustCompile(`<img[^>]+src="(/static/posters/[^"]+)"`)
	xfpSeriesRe   = regexp.MustCompile(`>\s*(\d+)\s+сери[яий]\s*<`)
	xfpLiRe       = regexp.MustCompile(`(?s)<li[^>]*>\s*<span>([^<]+?)</span>(.*?)</li>`)
	linkTextRe    = regexp.MustCompile(`(?s)<a[^>]*>(.*?)</a>`)
	xfpPlotRe     = regexp.MustCompile(`(?s)<div class="[^"]*full-text[^"]*">(.*?)</div>`)
	xfpSpeedbarRe = regexp.MustCompile(`(?s)<div class="speedbar[^"]*">(.*?)</div>`)
)

// parseXFPPage разбирает страницу тайтла; slots — сколько слотов плеера
// на ней размечено.
func parseXFPPage(html, base string) (titlePage, int, bool) {
	var p titlePage
	id := xfpIDRe.FindStringSubmatch(html)
	h1 := h1Re.FindStringSubmatchIndex(html)
	if id == nil || h1 == nil {
		return titlePage{}, 0, false
	}
	p.ID = id[1]
	p.Title, p.Season = splitSeason(embeds.Text(html[h1[2]:h1[3]]))
	// Карточки «похожих» ниже по странице размечены так же: всё, что
	// относится к тайтлу, ищется от заголовка до плеера.
	body := html[h1[0]:]
	if i := strings.Index(body, "data-player-anime-id"); i > 0 {
		body = body[:i]
	}
	if m := xfpOrigRe.FindStringSubmatch(body); m != nil {
		p.Original = embeds.Text(m[1])
	}
	if m := xfpPosterRe.FindStringSubmatch(body); m != nil {
		p.Poster = absolute(base, m[1])
	}
	if m := xfpSeriesRe.FindStringSubmatch(body); m != nil {
		p.Aired, _ = strconv.Atoi(m[1])
	}
	for _, li := range xfpLiRe.FindAllStringSubmatch(body, -1) {
		key := strings.TrimSuffix(strings.TrimSpace(li[1]), ":")
		val := embeds.Text(li[2])
		switch key {
		case "Тип":
			p.Movie = strings.EqualFold(val, "Фильм")
		case "Год":
			p.Year = yearOf(val)
		case "Статус":
			p.Finished = finishedStatus(val)
			if p.Year == 0 {
				p.Year = yearOf(val)
			}
		case "Жанр":
			for _, a := range linkTextRe.FindAllStringSubmatch(li[2], -1) {
				if g := embeds.Text(a[1]); g != "" {
					p.Genres = append(p.Genres, g)
				}
			}
		case "Длительность":
			p.Minutes = minutes(val)
		}
	}
	if m := xfpSpeedbarRe.FindStringSubmatch(html); m != nil && strings.Contains(embeds.Text(m[1]), "Фильм") {
		p.Movie = true
	}
	if m := xfpPlotRe.FindStringSubmatch(body); m != nil {
		p.Plot = embeds.Text(strings.ReplaceAll(m[1], "</p>", "</p>\n"))
	}
	return p, len(xfpSlotRe.FindAllString(html, -1)), true
}

func (x *xfp) players(_ context.Context, pg titlePage, _ int) (players, error) {
	if pg.geoHidden {
		return players{}, fmt.Errorf("%s: %w", x.p.name, errGeoHidden)
	}
	return players{MAL: pg.MAL, CVHPub: pg.CVHPub, Kodik: pg.Kodik, Referer: pg.URL}, nil
}

func (x *xfp) walk(ctx context.Context, full bool, fn func(titlePage) error) error {
	fresh, err := x.fresh(ctx)
	if err != nil && !full {
		return err
	}
	var ids []string
	if full {
		for _, l := range fresh {
			ids = append(ids, l.ID)
		}
		all, err := x.sitemap(ctx)
		if err != nil {
			return err
		}
		ids = append(ids, all...)
	} else {
		ids = x.marks.changed(fresh)
		for _, id := range ids {
			// Свежая серия — повод перечитать и сохранённую страницу.
			x.pages.Delete(id)
		}
	}
	return walkIDs(ctx, ids, x.page, fn)
}

// fresh — тайтлы главной и первой страницы каталога: каталог отсортирован
// по обновлению.
func (x *xfp) fresh(ctx context.Context) ([]listed, error) {
	var out []listed
	for _, u := range []string{x.base + "/", x.base + "/anime/"} {
		resp, err := x.p.c.Get(ctx, u, map[string]string{"Accept": "text/html"})
		if err != nil {
			return nil, err
		}
		if resp.Status != 200 {
			return nil, fmt.Errorf("%s: %s HTTP %d: %w", x.p.name, u, resp.Status, statusKind(resp.Status))
		}
		out = append(out, parseXFPCards(resp.Text())...)
	}
	return out, nil
}

var (
	xfpCardRe   = regexp.MustCompile(`<div class="(?:jutsu-item|krasik)[ "]`)
	xfpHrefRe   = regexp.MustCompile(`href="(?:https?://[^/"]+)?/(\d+)-[^"/]+\.html"`)
	xfpMarkerRe = regexp.MustCompile(`>\s*([^<]*\d+\s+сери[яий][^<]*?)\s*<`)
	xfpLocRe    = regexp.MustCompile(`<loc>https?://[^/<]+/(\d+)-[^<]+\.html</loc>`)
	xfpMapRe    = regexp.MustCompile(`<loc>([^<]*anime_pages[^<]*)</loc>`)
)

// parseXFPCards — карточки тайтлов в основной колонке (без боковых блоков):
// номер и отметка «N серий».
func parseXFPCards(html string) []listed {
	if i := strings.Index(html, "<main"); i >= 0 {
		html = html[i:]
	}
	if j := strings.Index(html, "</main>"); j >= 0 {
		html = html[:j]
	}
	var out []listed
	for _, card := range xfpCardRe.Split(html, -1)[1:] {
		h := xfpHrefRe.FindStringSubmatch(card)
		if h == nil {
			continue
		}
		l := listed{ID: h[1]}
		if m := xfpMarkerRe.FindStringSubmatch(card); m != nil {
			l.Marker = strings.TrimSpace(m[1])
		}
		out = append(out, l)
	}
	return out
}

// sitemap — номера всех тайтлов из карты сайта.
func (x *xfp) sitemap(ctx context.Context) ([]string, error) {
	resp, err := x.p.c.Get(ctx, x.base+"/sitemap.xml", nil)
	if err != nil {
		return nil, err
	}
	if resp.Status != 200 {
		return nil, fmt.Errorf("%s: карта сайта HTTP %d: %w", x.p.name, resp.Status, statusKind(resp.Status))
	}
	m := xfpMapRe.FindStringSubmatch(resp.Text())
	if m == nil {
		return nil, fmt.Errorf("%s: в карте сайта нет списка тайтлов: %w", x.p.name, kernel.ErrUnavailable)
	}
	resp, err = x.p.c.Get(ctx, m[1], nil)
	if err != nil {
		return nil, err
	}
	if resp.Status != 200 {
		return nil, fmt.Errorf("%s: список тайтлов HTTP %d: %w", x.p.name, resp.Status, statusKind(resp.Status))
	}
	return parseLocIDs(resp.Text()), nil
}

func parseLocIDs(xml string) []string {
	var out []string
	for _, m := range xfpLocRe.FindAllStringSubmatch(xml, -1) {
		out = append(out, m[1])
	}
	return out
}

func (x *xfp) search(ctx context.Context, query string, limit int) ([]titlePage, error) {
	ids, err := dleSearch(ctx, x.p, x.base, query, func(html string) []string {
		var ids []string
		for _, l := range parseXFPCards(html) {
			ids = append(ids, l.ID)
		}
		return ids
	})
	if err != nil {
		return nil, err
	}
	return pagesOf(ctx, ids, limit, x.page), nil
}

// dleSearch — поиск DataLife Engine: POST формы быстрого поиска.
func dleSearch(ctx context.Context, p *Provider, base, query string, parse func(string) []string) ([]string, error) {
	form := url.Values{"do": {"search"}, "subaction": {"search"}, "story": {query}}
	resp, err := p.c.PostForm(ctx, base+"/index.php?do=search", form, map[string]string{
		"Accept": "text/html", "Referer": base + "/", "Origin": base,
	})
	if err != nil {
		return nil, err
	}
	if resp.Status != 200 {
		return nil, fmt.Errorf("%s: поиск HTTP %d: %w", p.name, resp.Status, statusKind(resp.Status))
	}
	return parse(resp.Text()), nil
}
