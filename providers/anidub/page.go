package anidub

import (
	"encoding/json"
	"html"
	"regexp"
	"strconv"
	"strings"

	"github.com/niazleushkin/kino/internal/app/matching"
	"github.com/niazleushkin/kino/providers/embeds"
)

// titlePage — разобранная страница тайтла.
type titlePage struct {
	ID       string
	Title    string // по-русски, без сезона и счётчика серий
	Original string // ромадзи или английское
	Season   int    // 0 — не сказано
	Year     int
	Plot     string
	Genres   []string
	Poster   string
	Movie    bool
	// Done/Total — «серии 1 из 24», «[28 из 28]»; Total 0 — «из XX».
	Done, Total int
	// Player — iframe своего плеера AniDub: в нём все серии.
	Player string
}

func (p titlePage) seasonNo() int {
	if p.Movie {
		return 0
	}
	if p.Season > 0 {
		return p.Season
	}
	return 1
}

func (p titlePage) finished() bool { return p.Total > 0 && p.Done >= p.Total }

var (
	headRe    = regexp.MustCompile(`(?s)<(h[1-4])>(.*?)</h[1-4]>`)
	countRe   = regexp.MustCompile(`(?i)(\d+)\s*из\s*(\d+|xx)`)
	seasonRe  = regexp.MustCompile(`(?i)сезон\s+(\d{1,2})`)
	bracketRe = regexp.MustCompile(`\s*\[[^\]]*\]\s*$`)
	yearRe    = regexp.MustCompile(`/xfsearch/year/(\d{4})/`)
	ogImageRe = regexp.MustCompile(`<meta property="og:image" content="([^"]+)"`)
	genreRe   = regexp.MustCompile(`(?s)<li><span>Жанр:</span>(.*?)</li>`)
	linkTxtRe = regexp.MustCompile(`(?s)<a[^>]*>(.*?)</a>`)
	fdescRe   = regexp.MustCompile(`(?s)<div class="fdesc[^"]*"[^>]*>(.*?)</div>`)
	paraRe    = regexp.MustCompile(`(?s)<p>(.*?)</p>`)
	fmetaRe   = regexp.MustCompile(`(?s)<div class="fmeta[^"]*"[^>]*>(.*?)</div>`)
	tabRe     = regexp.MustCompile(`<span data="([^"]+)">([^<]+)</span>`)
	idRe      = regexp.MustCompile(`/(\d+)-[^/"]+\.html`)
)

// parseTitlePage разбирает страницу тайтла. У сайта две вёрстки (сверено
// 2026-10-03):
//   - новая: h1 «Монолог фармацевта», h3 «Kusuriya no Hitorigoto»,
//     h4 «Сезон 3, серии 1 из 24»;
//   - старая: h2 «Провожающая… / Sousou no Frieren [28 из 28]».
//
// Блоки «Информация» и т. п. — тоже h3, поэтому заголовки берутся только из
// шапки карточки (div.fright до списка свойств).
func parseTitlePage(id, page string) (titlePage, bool) {
	p := titlePage{ID: id}
	head := page
	if i := strings.Index(page, `<div class="fright`); i >= 0 {
		head = page[i:]
		if j := strings.Index(head, `<ul class="flist">`); j > 0 {
			head = head[:j]
		}
	}
	for _, m := range headRe.FindAllStringSubmatch(head, -1) {
		text := strings.TrimSpace(embeds.Text(m[2]))
		switch m[1] {
		case "h1":
			if p.Title == "" {
				p.Title = text
			}
		case "h2":
			if p.Title == "" {
				p.Title, p.Original = splitNames(text)
				p.Done, p.Total = counts(text)
			}
		case "h3":
			if p.Original == "" {
				p.Original = text
			}
		case "h4":
			if s := seasonRe.FindStringSubmatch(text); s != nil {
				p.Season, _ = strconv.Atoi(s[1])
			}
			p.Done, p.Total = counts(text)
		}
	}
	if p.Title == "" {
		return titlePage{}, false
	}
	// «Название 2 сезон» в самом имени — как у других аниме-площадок.
	if base, s := matching.SplitSeason(p.Title); s > 0 {
		p.Title = base
		if p.Season == 0 {
			p.Season = s
		}
	}
	if base, s := matching.SplitSeason(p.Original); s > 0 {
		p.Original = base
		if p.Season == 0 {
			p.Season = s
		}
	}
	if m := yearRe.FindStringSubmatch(head); m != nil {
		p.Year, _ = strconv.Atoi(m[1])
	}
	if m := fmetaRe.FindStringSubmatch(head); m != nil {
		p.Movie = strings.Contains(m[1], "/anime_movie/")
	}
	if m := ogImageRe.FindStringSubmatch(page); m != nil {
		p.Poster = html.UnescapeString(m[1])
	}
	if m := genreRe.FindStringSubmatch(page); m != nil {
		for _, g := range linkTxtRe.FindAllStringSubmatch(m[1], -1) {
			if t := strings.TrimSpace(embeds.Text(g[1])); t != "" {
				p.Genres = append(p.Genres, capitalize(t))
			}
		}
	}
	if m := fdescRe.FindStringSubmatch(page); m != nil {
		var paras []string
		for _, para := range paraRe.FindAllStringSubmatch(m[1], -1) {
			if t := strings.TrimSpace(embeds.Text(para[1])); t != "" {
				paras = append(paras, t)
			}
		}
		p.Plot = strings.Join(paras, "\n\n")
	}
	// Вкладки плееров: «ПЛЕЕР #1» — свой, дальше бывает Sibnet по сериям.
	for _, t := range tabRe.FindAllStringSubmatch(page, -1) {
		if u := html.UnescapeString(t[1]); strings.Contains(u, "index.php?v=") {
			p.Player = u
			break
		}
	}
	return p, true
}

// splitNames — «Русское / Original [28 из 28]» на два названия.
func splitNames(s string) (string, string) {
	s = strings.TrimSpace(bracketRe.ReplaceAllString(s, ""))
	ru, orig, _ := strings.Cut(s, " / ")
	return strings.TrimSpace(ru), strings.TrimSpace(orig)
}

// counts — «серии 1 из 24», «[28 из 28]»; «из XX» — всего не известно.
func counts(s string) (int, int) {
	m := countRe.FindStringSubmatch(s)
	if m == nil {
		return 0, 0
	}
	done, _ := strconv.Atoi(m[1])
	total, _ := strconv.Atoi(m[2])
	return done, total
}

func capitalize(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

// idsIn — номера тайтлов в ссылках страницы, по порядку и без повторов.
func idsIn(page string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range idRe.FindAllStringSubmatch(page, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// playerPage — плеер AniDub: все серии тайтла с их адресами у плеера.
type playerPage struct {
	Origin   string
	Episodes []playerEpisode
	// TTL — сколько живёт подписанная ссылка на поток (streamTtl).
	TTLSec int
}

type playerEpisode struct {
	Number int
	Link   string // «/s3/ac29…»: параметр v у vid.php
	Poster string // от корня плеера
}

var ctxRe = regexp.MustCompile(`(?s)window\.PLAYER_CONTEXT\s*=\s*(\{.*?\});\s*\n`)

var labelNumRe = regexp.MustCompile(`^\s*(\d+)\s*серия`)

// parsePlayer разбирает страницу плеера: серии лежат в PLAYER_CONTEXT —
// JSON с адресом, подписью («2 серия») и кадром каждой серии. У фильма
// серия одна и подписана «0 серия».
func parsePlayer(origin, page string) (playerPage, bool) {
	m := ctxRe.FindStringSubmatch(page)
	if m == nil {
		return playerPage{}, false
	}
	var raw struct {
		Episodes []struct {
			Link   string `json:"link"`
			Label  string `json:"label"`
			Poster string `json:"poster"`
		} `json:"episodes"`
		CurrentLink string `json:"currentLink"`
		StreamTTL   int    `json:"streamTtl"`
	}
	if err := json.Unmarshal([]byte(m[1]), &raw); err != nil {
		return playerPage{}, false
	}
	p := playerPage{Origin: origin, TTLSec: raw.StreamTTL}
	seen := map[int]bool{}
	for _, e := range raw.Episodes {
		n := 0
		if l := labelNumRe.FindStringSubmatch(e.Label); l != nil {
			n, _ = strconv.Atoi(l[1])
		}
		if e.Link == "" || seen[n] {
			continue
		}
		seen[n] = true
		p.Episodes = append(p.Episodes, playerEpisode{Number: n, Link: e.Link, Poster: e.Poster})
	}
	if len(p.Episodes) == 0 && raw.CurrentLink != "" {
		p.Episodes = []playerEpisode{{Number: 0, Link: raw.CurrentLink}}
	}
	return p, len(p.Episodes) > 0
}
