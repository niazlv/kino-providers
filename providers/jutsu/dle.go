package jutsu

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	"github.com/niazleushkin/kino/providers/embeds"
)

const dleBase = "https://jutsu-anime.org"

// dle — движок jutsu-anime.org: DataLife Engine с вёрсткой, срисованной с
// jut.su (сверено 2026-10-03).
//
// На странице тайтла — iframe Kodik (сериала или фильма) и описание с
// полями «Синонимы», «Сезон», «Дата выхода», «Жанр», «Статус». Внешних
// номеров нет: склейка идёт по названиям — русскому, ромадзи и синонимам.
// Вид и год ещё раз названы в блоке «Части аниме» строкой этой же
// страницы: «[ТВ-сериал, 2026]».
type dle struct {
	p     *Provider
	pages *embeds.Cache[string, titlePage]
	marks markers
}

func newDLE(hc *http.Client) *Provider {
	c := embeds.NewClient(hc, 400*time.Millisecond)
	p := newProvider(OrgID, "Jutsu-anime.org", dleBase, c)
	p.eng = &dle{p: p, pages: embeds.NewCache[string, titlePage](15*time.Minute, 2000)}
	return p
}

func (d *dle) page(ctx context.Context, id string) (titlePage, error) {
	if pg, ok := d.pages.Get(id); ok {
		return pg, nil
	}
	resp, err := d.p.c.Get(ctx, dleBase+"/index.php?newsid="+url.QueryEscape(id), map[string]string{"Accept": "text/html"})
	if err != nil {
		return titlePage{}, err
	}
	if resp.Status != 200 {
		return titlePage{}, fmt.Errorf("jutsu-anime.org: тайтл %s: HTTP %d: %w", id, resp.Status, statusKind(resp.Status))
	}
	pg, ok := parseDLEPage(resp.Text())
	if !ok {
		return titlePage{}, fmt.Errorf("jutsu-anime.org: тайтл %s не разобран: %w", id, kernel.ErrNotFound)
	}
	d.pages.Put(id, pg)
	return pg, nil
}

var (
	dleCanonicalRe = regexp.MustCompile(`<link rel="canonical" href="([^"]+)"`)
	dlePostIDRe    = regexp.MustCompile(`name="post_id" id="post_id" value="(\d+)"`)
	dleOrigRe      = regexp.MustCompile(`(?s)<div class="video_plate_title">.*?<h2>(.*?)</h2>`)
	dleKodikRe     = regexp.MustCompile(`<iframe[^>]+src="((?:https?:)?//kodik[^"]+)"`)
	dleInfoRe      = regexp.MustCompile(`(?s)<div class="under_video_additional[^"]*"[^>]*>(.*?)</div>`)
	dlePlotRe      = regexp.MustCompile(`(?s)<p class="under_video uv_rounded_bottom[^"]*"[^>]*>(.*?)(?:<b>Части аниме|</p>)`)
	dleOgImageRe   = regexp.MustCompile(`<meta property="og:image" content="([^"]+)"`)
	dlePartRe      = regexp.MustCompile(`<a href="([^"]+)">[^<]*</a>\s*\[([^\]]+)\]`)
	dleBrRe        = regexp.MustCompile(`(?i)<br\s*/?>`)
)

func parseDLEPage(html string) (titlePage, bool) {
	var p titlePage
	if m := dleCanonicalRe.FindStringSubmatch(html); m != nil {
		p.URL = m[1]
	}
	if m := dlePostIDRe.FindStringSubmatch(html); m != nil {
		p.ID = m[1]
	}
	h1 := h1Re.FindStringSubmatch(html)
	if p.ID == "" || h1 == nil {
		return titlePage{}, false
	}
	p.Title, p.Season = splitSeason(embeds.Text(h1[1]))
	single := false
	if m := dleOrigRe.FindStringSubmatch(html); m != nil {
		p.Original = embeds.Text(m[1])
	}
	if m := dleKodikRe.FindStringSubmatch(html); m != nil {
		p.Kodik = httpsURL(m[1])
		single = strings.Contains(m[1], "/video/")
	}
	if m := dleInfoRe.FindStringSubmatch(html); m != nil {
		for _, line := range dleBrRe.Split(m[1], -1) {
			key, val, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			key = embeds.Text(key)
			text := strings.TrimSuffix(embeds.Text(val), ".")
			switch key {
			case "Синонимы":
				p.AltTitles = splitList(text)
			case "Сезон":
				if p.Year == 0 {
					p.Year = yearOf(text)
				}
			case "Дата выхода":
				if y := yearOf(text); y > 0 {
					p.Year = y
				}
			case "Жанр":
				for _, a := range linkTextRe.FindAllStringSubmatch(val, -1) {
					if g := embeds.Text(a[1]); g != "" {
						p.Genres = append(p.Genres, g)
					}
				}
			case "Статус":
				p.Finished = finishedStatus(text)
			}
		}
	}
	// «Части аниме» называют вид этой же страницы: «[Фильм, 2014]».
	for _, part := range dlePartRe.FindAllStringSubmatch(html, -1) {
		if p.URL == "" || part[1] != p.URL {
			continue
		}
		kind, year, _ := strings.Cut(part[2], ",")
		if strings.EqualFold(strings.TrimSpace(kind), "Фильм") {
			p.Movie = true
		}
		if p.Year == 0 {
			p.Year = yearOf(year)
		}
	}
	// Вид пишет только «Части аниме». Без него одиночное видео — фильм,
	// лишь если это видно по названию (см. movieByName).
	if single && !p.Movie {
		p.Movie = movieByName(p.Title, p.Original)
	}
	if m := dlePlotRe.FindStringSubmatch(html); m != nil {
		p.Plot = embeds.Text(dleBrRe.ReplaceAllString(m[1], "\n"))
	}
	if m := dleOgImageRe.FindStringSubmatch(html); m != nil {
		p.Poster = m[1]
	}
	return p, true
}

func (d *dle) players(_ context.Context, pg titlePage, _ int) (players, error) {
	return players{Kodik: pg.Kodik, Referer: pg.URL}, nil
}

func (d *dle) walk(ctx context.Context, full bool, fn func(titlePage) error) error {
	fresh, err := d.fresh(ctx)
	if err != nil && !full {
		return err
	}
	var ids []string
	if full {
		for _, l := range fresh {
			ids = append(ids, l.ID)
		}
		all, err := d.sitemap(ctx)
		if err != nil {
			return err
		}
		ids = append(ids, all...)
	} else {
		ids = d.marks.changed(fresh)
		for _, id := range ids {
			d.pages.Delete(id)
		}
	}
	return walkIDs(ctx, ids, d.page, fn)
}

var (
	dleCardRe   = regexp.MustCompile(`<div class="all_anime_global[ "]`)
	dleHrefRe   = regexp.MustCompile(`href="` + regexp.QuoteMeta(dleBase) + `/(\d+)-[^"/]+\.html"`)
	dleMarkerRe = regexp.MustCompile(`(?s)<div class="aailines">(.*?)</div>`)
	dleLocRe    = regexp.MustCompile(`<loc>` + regexp.QuoteMeta(dleBase) + `/(\d+)-[^<]+\.html</loc>`)
)

// parseDLECards — карточки тайтлов: номер и строка «ТВ-сериал, 2026 Серий:
// 12» — по ней видно, что вышла серия.
func parseDLECards(html string) []listed {
	var out []listed
	for _, card := range dleCardRe.Split(html, -1)[1:] {
		h := dleHrefRe.FindStringSubmatch(card)
		if h == nil {
			continue
		}
		l := listed{ID: h[1]}
		if m := dleMarkerRe.FindStringSubmatch(card); m != nil {
			l.Marker = embeds.Text(m[1])
		}
		out = append(out, l)
	}
	return out
}

func (d *dle) fresh(ctx context.Context) ([]listed, error) {
	resp, err := d.p.c.Get(ctx, dleBase+"/", map[string]string{"Accept": "text/html"})
	if err != nil {
		return nil, err
	}
	if resp.Status != 200 {
		return nil, fmt.Errorf("jutsu-anime.org: главная HTTP %d: %w", resp.Status, statusKind(resp.Status))
	}
	return parseDLECards(resp.Text()), nil
}

func (d *dle) sitemap(ctx context.Context) ([]string, error) {
	resp, err := d.p.c.Get(ctx, dleBase+"/news_pages.xml", nil)
	if err != nil {
		return nil, err
	}
	if resp.Status != 200 {
		return nil, fmt.Errorf("jutsu-anime.org: карта сайта HTTP %d: %w", resp.Status, statusKind(resp.Status))
	}
	var out []string
	for _, m := range dleLocRe.FindAllStringSubmatch(resp.Text(), -1) {
		out = append(out, m[1])
	}
	return out, nil
}

func (d *dle) search(ctx context.Context, query string, limit int) ([]titlePage, error) {
	ids, err := dleSearch(ctx, d.p, dleBase, query, func(html string) []string {
		if i := strings.Index(html, `id="dle-content"`); i >= 0 {
			html = html[i:]
		}
		var ids []string
		for _, m := range dleHrefRe.FindAllStringSubmatch(html, -1) {
			ids = append(ids, m[1])
		}
		return ids
	})
	if err != nil {
		return nil, err
	}
	return pagesOf(ctx, dedupe(ids), limit, d.page), nil
}

func dedupe(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
