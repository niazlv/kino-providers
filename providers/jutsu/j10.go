package jutsu

import (
	"context"
	"encoding/json"
	"errors"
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

const j10Base = "https://jutsu-anime.ru"

// j10 — движок jutsu-anime.ru: WordPress с плагином каталога jutsu10
// (сверено 2026-10-03).
//
// Каталог построен по Shikimori: страница франшизы /anime/{slug-MAL}/
// перечисляет сезоны (у каждого свой номер MAL и свои серии), фильмы и
// OVA; у сезона и фильма своя страница /anime/{франшиза}/{slug-MAL}/. Номер
// площадки — путь «франшиза/выпуск»: по одному номеру MAL страницу не
// открыть.
//
// Плееры отдаёт admin-ajax.php?action=j10_player по номеру MAL и серии
// (у фильма — серия 0), для каждого плеера свой запрос: alloha (балансер
// Alloha), kodik (iframe одной серии), rewall (api.nextembed.ws, не
// разбираем). Плееры видны и из-за границы, но Kodik за ними — только
// российскому адресу.
//
// Хостинг Beget под нагрузкой включает защиту: вместо ответа — страница,
// которая ставит cookie скриптом и перезагружается. Её мы не обходим:
// такой ответ — «площадка занята», и плеер уходит на соседнюю.
type j10 struct {
	p     *Provider
	pages *embeds.Cache[string, titlePage]
	// plays — плееры серии. Адреса стабильные (у Alloha — номер
	// произведения и серии, у Kodik — номер и хеш серии), а запрос за ними
	// — тот самый POST, на частые повторы которого просыпается защита
	// хостинга: на старт серии платформа спрашивает озвучки, поток и
	// разметку, и без памяти это шесть запросов за секунды.
	plays *embeds.Cache[string, players]
}

func newJ10(hc *http.Client) *Provider {
	// Пауза больше обычной: частые запросы и будят защиту хостинга.
	c := embeds.NewClient(hc, time.Second)
	p := newProvider(RuID, "Jutsu-anime.ru", j10Base, c)
	p.eng = &j10{p: p,
		pages: embeds.NewCache[string, titlePage](15*time.Minute, 2000),
		plays: embeds.NewCache[string, players](3*time.Hour, 2000)}
	return p
}

// errBegetStub — хостинг ответил заглушкой своей защиты от ботов.
var errBegetStub = fmt.Errorf("jutsu-anime.ru: защита хостинга просит cookie, пережидаем: %w", kernel.ErrBusy)

func begetStub(body string) bool {
	return len(body) < 2048 && strings.Contains(body, "beget=begetok")
}

func (j *j10) get(ctx context.Context, u string) (string, error) {
	resp, err := j.p.c.Get(ctx, u, map[string]string{"Accept": "text/html"})
	if err != nil {
		return "", err
	}
	body := resp.Text()
	if begetStub(body) {
		return "", errBegetStub
	}
	if resp.Status != 200 {
		return "", fmt.Errorf("jutsu-anime.ru: %s HTTP %d: %w", u, resp.Status, statusKind(resp.Status))
	}
	return body, nil
}

func (j *j10) page(ctx context.Context, id string) (titlePage, error) {
	if pg, ok := j.pages.Get(id); ok {
		return pg, nil
	}
	if !j10IDRe.MatchString(id) {
		return titlePage{}, fmt.Errorf("jutsu-anime.ru: номер %q не путь выпуска: %w", id, kernel.ErrNotFound)
	}
	u := j10Base + "/anime/" + id + "/"
	html, err := j.get(ctx, u)
	if err != nil {
		return titlePage{}, err
	}
	pg, more, ok := parseJ10Release(html, id)
	if !ok {
		return titlePage{}, fmt.Errorf("jutsu-anime.ru: выпуск %s не разобран: %w", id, kernel.ErrNotFound)
	}
	pg.URL = u
	// Серии площадка показывает по сотне, остальные — на ?ep_page=N.
	for n := 2; more && n <= 60; n++ {
		html, err := j.get(ctx, fmt.Sprintf("%s?ep_page=%d", u, n))
		if err != nil {
			break
		}
		var next titlePage
		next, more, _ = parseJ10Release(html, id)
		pg.EpisodeNums = append(pg.EpisodeNums, next.EpisodeNums...)
	}
	pg.EpisodeNums = uniqueInts(pg.EpisodeNums)
	j.pages.Put(id, pg)
	return pg, nil
}

var (
	// j10IDRe — номер площадки: «франшиза-MAL/выпуск-MAL».
	j10IDRe         = regexp.MustCompile(`^[a-z0-9-]+-\d+/[a-z0-9-]+-(\d+)$`)
	j10SectionRe    = regexp.MustCompile(`(?s)<section class="j10-season" id="j10-release-(\d+)">(.*?)</section>`)
	j10H2Re         = regexp.MustCompile(`(?s)<h2>(.*?)</h2>`)
	j10H2LinkRe     = regexp.MustCompile(`<h2><a href="` + regexp.QuoteMeta(j10Base) + `/anime/([a-z0-9-]+-\d+/[a-z0-9-]+-\d+)/"`)
	j10BadgeRe      = regexp.MustCompile(`class="j10-badge ([a-z0-9-]+)">([^<]*)<`)
	j10KeyRe        = regexp.MustCompile(`data-j10-key="(\d+):(\d+)"`)
	j10MoreRe       = regexp.MustCompile(`data-more-release="(\d+)"`)
	j10FactRe       = regexp.MustCompile(`(?s)<dt>([^<]*)</dt><dd>(.*?)</dd>`)
	j10SynopsisRe   = regexp.MustCompile(`(?s)<div class="j10-synopsis">(.*?)</div>`)
	j10PosterRe     = regexp.MustCompile(`<img class="j10-title-poster" src="([^"]+)"`)
	j10FilmRe       = regexp.MustCompile(`<a class="j10-episode-button j10-film-button" id="j10-release-(\d+)"[^>]*href="` + regexp.QuoteMeta(j10Base) + `/anime/([a-z0-9-]+-\d+/[a-z0-9-]+-\d+)/" title="([^"]*)"`)
	j10SeasonNameRe = regexp.MustCompile(`^(.*?)\s+(\d{1,2})\s+сезон(?:[\s,(]|$)`)
	j10WatchRe      = regexp.MustCompile(`(?i)\s+(?:все серии\s+)?смотреть онлайн\s*$`)
)

// parseJ10Release разбирает страницу выпуска (сезона или фильма); more —
// у серий есть следующая страница.
func parseJ10Release(html, id string) (titlePage, bool, bool) {
	m := j10IDRe.FindStringSubmatch(id)
	if m == nil {
		return titlePage{}, false, false
	}
	mal := m[1]
	p := titlePage{ID: id, MAL: mal}
	var more bool
	found := false
	for _, sec := range j10SectionRe.FindAllStringSubmatch(html, -1) {
		if sec[1] != mal {
			continue
		}
		found = true
		applyJ10Section(&p, sec[2])
		more = j10MoreRe.MatchString(sec[2])
	}
	if !found {
		// У фильма нет сезонной секции: плеер стоит прямо на странице, серия 0.
		h1 := h1Re.FindStringSubmatch(html)
		if h1 == nil || !strings.Contains(html, `data-release="`+mal+`" data-episode="0"`) {
			return titlePage{}, false, false
		}
		p.Title = j10WatchRe.ReplaceAllString(embeds.Text(h1[1]), "")
		p.Movie = true
	}
	for _, f := range j10FactRe.FindAllStringSubmatch(html, -1) {
		key := strings.TrimSuffix(strings.TrimSpace(f[1]), ":")
		val := embeds.Text(f[2])
		switch key {
		case "Оригинальное название":
			p.Original = val
		case "Год выхода":
			if y := yearOf(val); y > 0 {
				p.Year = y
			}
		case "Жанры":
			for _, a := range linkTextRe.FindAllStringSubmatch(f[2], -1) {
				if g := embeds.Text(a[1]); g != "" {
					p.Genres = append(p.Genres, g)
				}
			}
		}
	}
	if s := j10SynopsisRe.FindStringSubmatch(html); s != nil {
		p.Plot = embeds.Text(strings.ReplaceAll(s[1], "</p>", "</p>\n"))
	}
	if s := j10PosterRe.FindStringSubmatch(html); s != nil {
		p.Poster = s[1]
	}
	return p, more, true
}

// applyJ10Section — сезон из его секции: название без маркера сезона, номер
// сезона и год из значков, серии из кнопок.
func applyJ10Section(p *titlePage, sec string) {
	if h := j10H2Re.FindStringSubmatch(sec); h != nil {
		p.Title, p.Season = j10SeasonName(embeds.Text(h[1]))
	}
	for _, b := range j10BadgeRe.FindAllStringSubmatch(sec, -1) {
		switch b[1] {
		case "j10-badge-season":
			// «3 сезон, часть 2»: часть сезоном не считается.
			if n := firstNum(b[2]); n > 0 {
				p.Season = n
			}
		case "j10-badge-year":
			if y := yearOf(b[2]); y > 0 {
				p.Year = y
			}
		}
	}
	for _, k := range j10KeyRe.FindAllStringSubmatch(sec, -1) {
		if k[1] != p.MAL {
			continue
		}
		if n, _ := strconv.Atoi(k[2]); n > 0 {
			p.EpisodeNums = append(p.EpisodeNums, n)
		}
	}
	p.Aired = len(p.EpisodeNums)
}

// j10SeasonName: «Атака титанов 4 сезон (Финал), часть 1» -> («Атака
// титанов», 4).
func j10SeasonName(h2 string) (string, int) {
	if m := j10SeasonNameRe.FindStringSubmatch(h2); m != nil {
		n, _ := strconv.Atoi(m[2])
		return strings.TrimSpace(m[1]), n
	}
	return splitSeason(h2)
}

// parseJ10Franchise — выпуски со страницы франшизы: сезоны с сериями и
// фильмы. Описаний и жанров здесь нет — их даёт страница выпуска, но для
// склейки хватает номера MAL. Анонсы без серий пропускаются: смотреть там
// нечего. OVA и спешлы не берутся.
func parseJ10Franchise(html string) []titlePage {
	var out []titlePage
	for _, sec := range j10SectionRe.FindAllStringSubmatch(html, -1) {
		link := j10H2LinkRe.FindStringSubmatch(sec[2])
		if link == nil {
			continue
		}
		p := titlePage{ID: link[1], MAL: sec[1], URL: j10Base + "/anime/" + link[1] + "/"}
		applyJ10Section(&p, sec[2])
		if len(p.EpisodeNums) == 0 {
			continue
		}
		if j10MoreRe.MatchString(sec[2]) {
			// Серий больше сотни: точный список даст страница выпуска.
			p.EpisodeNums = nil
		}
		p.Poster = j10Base + "/j10-poster/" + p.MAL + "/400.webp"
		out = append(out, p)
	}
	for _, f := range j10FilmRe.FindAllStringSubmatch(html, -1) {
		out = append(out, titlePage{
			ID: f[2], MAL: f[1], URL: j10Base + "/anime/" + f[2] + "/",
			Title: embeds.Text(f[3]), Movie: true,
			Poster: j10Base + "/j10-poster/" + f[1] + "/400.webp",
		})
	}
	return out
}

// full — выпуск со страницы франшизы, дополненный его собственной
// страницей там, где франшизы не хватает. У фильма на странице франшизы
// нет года и оригинального названия, а без года склейка по названию
// запрещена — фильм, который у нас уже есть, заводился бы вторым тайтлом.
// Сезону хватает номера MAL и года со значка.
func (j *j10) full(ctx context.Context, pg titlePage) titlePage {
	if !pg.Movie {
		return pg
	}
	if p, err := j.page(ctx, pg.ID); err == nil {
		return p
	}
	return pg
}

func uniqueInts(xs []int) []int {
	seen := map[int]bool{}
	out := xs[:0]
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// j10Answer — ответ admin-ajax про плеер.
type j10Answer struct {
	Success bool `json:"success"`
	Data    struct {
		URL     string `json:"url"`
		Message string `json:"message"`
	} `json:"data"`
}

func (j *j10) players(ctx context.Context, pg titlePage, episode int) (players, error) {
	if pg.Movie {
		episode = 0
	}
	key := pg.MAL + "/" + strconv.Itoa(episode)
	if out, ok := j.plays.Get(key); ok {
		return out, nil
	}
	out := players{Referer: pg.URL}
	var lastErr error
	for _, source := range []string{"alloha", "kodik"} {
		u, err := j.player(ctx, pg, episode, source)
		if err != nil {
			lastErr = err
			continue
		}
		switch source {
		case "alloha":
			out.Alloha = u
		case "kodik":
			out.Kodik = u
		}
	}
	if out.empty() && lastErr != nil {
		return players{}, lastErr
	}
	// Заглушка защиты на одном из двух запросов — не повод запоминать
	// неполный ответ.
	if !errors.Is(lastErr, kernel.ErrBusy) {
		j.plays.Put(key, out)
	}
	return out, nil
}

func (j *j10) player(ctx context.Context, pg titlePage, episode int, source string) (string, error) {
	form := url.Values{
		"action": {"j10_player"}, "release": {pg.MAL},
		"episode": {strconv.Itoa(episode)}, "source": {source},
	}
	resp, err := j.p.c.PostForm(ctx, j10Base+"/wp-admin/admin-ajax.php", form, map[string]string{
		"Accept": "application/json", "Origin": j10Base, "Referer": pg.URL,
	})
	if err != nil {
		return "", err
	}
	if begetStub(resp.Text()) {
		return "", errBegetStub
	}
	if resp.Status != 200 {
		return "", fmt.Errorf("jutsu-anime.ru: плеер %s: HTTP %d: %w", source, resp.Status, statusKind(resp.Status))
	}
	return parseJ10Player(resp.Body, source)
}

func parseJ10Player(body []byte, source string) (string, error) {
	var a j10Answer
	if err := json.Unmarshal(body, &a); err != nil {
		return "", fmt.Errorf("jutsu-anime.ru: плеер %s: ответ не JSON: %w", source, kernel.ErrUnavailable)
	}
	if !a.Success || a.Data.URL == "" {
		return "", fmt.Errorf("jutsu-anime.ru: плеер %s: %q: %w", source, a.Data.Message, kernel.ErrNotFound)
	}
	return httpsURL(a.Data.URL), nil
}

func (j *j10) walk(ctx context.Context, full bool, fn func(titlePage) error) error {
	if !full {
		// Списка свежих серий у площадки нет: новые серии отслеживаемых
		// тайтлов добирает каталог, новые тайтлы — полный обход и досбор
		// при открытии аниме.
		return nil
	}
	maps, err := j.sitemaps(ctx)
	if err != nil {
		return err
	}
	for _, sm := range maps {
		xml, err := j.get(ctx, sm)
		if err != nil {
			return err
		}
		for _, fr := range parseJ10Franchises(xml) {
			if err := ctx.Err(); err != nil {
				return err
			}
			html, err := j.get(ctx, fr)
			if err != nil {
				continue
			}
			for _, pg := range parseJ10Franchise(html) {
				if err := fn(j.full(ctx, pg)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

var (
	j10TitlesMapRe = regexp.MustCompile(`<loc>(` + regexp.QuoteMeta(j10Base) + `/j10-sitemap-titles-\d+\.xml)</loc>`)
	j10FranchiseRe = regexp.MustCompile(regexp.QuoteMeta(j10Base) + `/anime/[a-z0-9-]+-\d+/`)
)

func (j *j10) sitemaps(ctx context.Context) ([]string, error) {
	xml, err := j.get(ctx, j10Base+"/wp-sitemap.xml")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range j10TitlesMapRe.FindAllStringSubmatch(xml, -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("jutsu-anime.ru: в карте сайта нет списков франшиз: %w", kernel.ErrUnavailable)
	}
	return out, nil
}

// parseJ10Franchises — адреса франшиз из карты сайта или страницы поиска,
// без повторов, в порядке появления.
func parseJ10Franchises(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, u := range j10FranchiseRe.FindAllString(s, -1) {
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

// search — поиск сайта находит франшизы; выпуски берутся с их страниц.
// Открывается не больше трёх франшиз: лучшие результаты — первыми.
func (j *j10) search(ctx context.Context, query string, limit int) ([]titlePage, error) {
	html, err := j.get(ctx, j10Base+"/?s="+url.QueryEscape(query))
	if err != nil {
		return nil, err
	}
	if i := strings.Index(html, `<main`); i >= 0 {
		html = html[i:]
	}
	var out []titlePage
	for i, fr := range parseJ10Franchises(html) {
		if i >= 3 || len(out) >= limit {
			break
		}
		page, err := j.get(ctx, fr)
		if err != nil {
			continue
		}
		for _, pg := range parseJ10Franchise(page) {
			if len(out) < limit {
				out = append(out, j.full(ctx, pg))
			}
		}
	}
	return out, nil
}
