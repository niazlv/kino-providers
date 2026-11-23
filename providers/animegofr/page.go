package animegofr

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/niazleushkin/kino/internal/app/matching"
	"github.com/niazleushkin/kino/providers/embeds"
)

// titlePage — разобранная страница тайтла.
type titlePage struct {
	ID        string // номер записи DLE
	URL       string
	Title     string // без маркера сезона
	Season    int    // из заголовка; 0 — не сказано
	Original  string
	AltTitles []string
	Kind      string // тип площадки: ТВ-сериал, Фильм, ONA, OVA, Спешл
	Aired     int    // вышло серий
	Status    string
	Genres    []string
	Year      int
	Poster    string
	Plot      string
	Minutes   int // длительность серии

	// CVH — номер MAL и номер площадки у CDNVideoHub.
	MAL    string
	CVHPub string
	// KodikIframe — адрес плеера Kodik.
	KodikIframe string
}

var (
	canonicalRe = regexp.MustCompile(`<link rel="canonical" href="([^"]+)"`)
	postIDRe    = regexp.MustCompile(`name="post_id" id="post_id" value="(\d+)"`)
	idInURLRe   = regexp.MustCompile(`/(\d+)-[^/]*\.html`)
	h1Re        = regexp.MustCompile(`(?s)<h1[^>]*>(.*?)</h1>`)
	metaRe      = regexp.MustCompile(`(?s)<div class="page__meta[^"]*">(.*?)</div>`)
	liRe        = regexp.MustCompile(`(?s)<li[^>]*>\s*<span>([^<]+?)</span>(.*?)</li>`)
	linkTextRe  = regexp.MustCompile(`(?s)<a[^>]*>(.*?)</a>`)
	posterRe    = regexp.MustCompile(`(?s)class="page__poster[^"]*">\s*<img src="([^"]+)"`)
	plotRe      = regexp.MustCompile(`(?s)<div class="full-text p-relative">(.*?)</div>`)
	videoRe     = regexp.MustCompile(`<video-player[^>]*>`)
	kodikRe     = regexp.MustCompile(`<iframe data-src="((?:https?:)?//kodik[^"]+)"`)
	yearRe      = regexp.MustCompile(`\b(19|20)\d{2}\b`)
	numRe       = regexp.MustCompile(`\d+`)
	hoursRe     = regexp.MustCompile(`(\d+)\s*час`)
	minutesRe   = regexp.MustCompile(`(\d+)\s*мин`)
)

func parseTitlePage(html string) (titlePage, bool) {
	var p titlePage
	if m := canonicalRe.FindStringSubmatch(html); m != nil {
		p.URL = m[1]
		if id := idInURLRe.FindStringSubmatch(m[1]); id != nil {
			p.ID = id[1]
		}
	}
	if m := postIDRe.FindStringSubmatch(html); m != nil {
		p.ID = m[1]
	}
	h1 := h1Re.FindStringSubmatch(html)
	if p.ID == "" || h1 == nil {
		return titlePage{}, false
	}
	p.Title, p.Season = matching.SplitSeason(embeds.Text(h1[1]))
	if m := metaRe.FindStringSubmatch(html); m != nil {
		p.Original = embeds.Text(m[1])
	}

	for _, li := range liRe.FindAllStringSubmatch(html, -1) {
		key := strings.TrimSuffix(strings.TrimSpace(li[1]), ":")
		val := embeds.Text(li[2])
		switch key {
		case "Тип":
			p.Kind = val
		case "Эпизоды":
			if n := numRe.FindString(val); n != "" {
				p.Aired, _ = strconv.Atoi(n)
			}
		case "Статус":
			p.Status = val
		case "Жанр":
			for _, a := range linkTextRe.FindAllStringSubmatch(li[2], -1) {
				if g := embeds.Text(a[1]); g != "" {
					p.Genres = append(p.Genres, g)
				}
			}
		case "Выпуск":
			if y := yearRe.FindString(val); y != "" {
				p.Year, _ = strconv.Atoi(y)
			}
		case "Сезон":
			// «Осень 2010» — запасной год, когда даты выпуска нет.
			if y := yearRe.FindString(val); y != "" && p.Year == 0 {
				p.Year, _ = strconv.Atoi(y)
			}
		case "Длительность":
			p.Minutes = minutes(val)
		case "Др. названия":
			for _, t := range strings.Split(val, ",") {
				if t = strings.TrimSpace(t); t != "" {
					p.AltTitles = append(p.AltTitles, t)
				}
			}
		}
	}
	if m := posterRe.FindStringSubmatch(html); m != nil {
		p.Poster = absolute(m[1])
	}
	if m := plotRe.FindStringSubmatch(html); m != nil {
		p.Plot = embeds.Text(strings.ReplaceAll(m[1], "</p>", "</p>\n"))
	}
	if m := videoRe.FindString(html); m != "" {
		a := embeds.Attrs(m)
		// aggregator mali — номер MAL; другой агрегатор (kp) платформе как
		// номер MAL не годится.
		if a["data-aggregator"] == "mali" {
			p.MAL = a["data-title-id"]
		}
		p.CVHPub = a["data-publisher-id"]
	}
	if m := kodikRe.FindStringSubmatch(html); m != nil {
		p.KodikIframe = m[1]
	}
	return p, true
}

func minutes(s string) int {
	total := 0
	if m := hoursRe.FindStringSubmatch(s); m != nil {
		h, _ := strconv.Atoi(m[1])
		total += h * 60
	}
	if m := minutesRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		total += n
	}
	return total
}

func absolute(ref string) string {
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	b, _ := url.Parse(base + "/")
	return b.ResolveReference(u).String()
}

// movie — у площадки «Фильм» и одиночные OVA/спешлы без счётчика серий.
func (p titlePage) movie() bool {
	switch strings.ToLower(p.Kind) {
	case "фильм":
		return true
	case "ova", "спешл":
		return p.Aired <= 1
	}
	return false
}

// seasonNo — какой сезон произведения описывает страница. Сериал без
// маркера — первый: площадка заводит страницу на сезон, и «без номера»
// у неё значит «единственный или первый».
func (p titlePage) seasonNo() int {
	if p.movie() {
		return 0
	}
	if p.Season > 0 {
		return p.Season
	}
	return 1
}

var (
	cardRe    = regexp.MustCompile(`(?s)<article class="card.*?</article>`)
	cardURLRe = regexp.MustCompile(`href="(https://animego\.fr/\d+-[^"]+\.html)" class="card__link`)
	updRe     = regexp.MustCompile(`(?s)<div class="upd .*?class="upd__meta[^"]*">(.*?)</div>.*?href="(https://animego\.fr/\d+-[^"]+\.html)" class="upd__link`)
	cardSerRe = regexp.MustCompile(`(?s)class="card__series">(.*?)</div>`)
	locRe     = regexp.MustCompile(`<loc>(https://animego\.fr/\d+-[^<]+\.html)</loc>`)
)

// listed — тайтл в списке: адрес и отметка последней серии. По отметке
// обход понимает, у кого появилась новая серия, не открывая страницу.
type listed struct {
	URL    string
	Marker string
}

// parseCards — карточки раздела или поиска. Карусели и боковые блоки
// сюда не попадают: у них другая разметка.
func parseCards(html string) []listed {
	var out []listed
	for _, card := range cardRe.FindAllString(html, -1) {
		m := cardURLRe.FindStringSubmatch(card)
		if m == nil {
			continue
		}
		l := listed{URL: m[1]}
		if s := cardSerRe.FindStringSubmatch(card); s != nil {
			l.Marker = embeds.Text(s[1])
		}
		out = append(out, l)
	}
	return out
}

// parseUpdates — блок «Последние обновленные» на главной.
func parseUpdates(html string) []listed {
	var out []listed
	for _, m := range updRe.FindAllStringSubmatch(html, -1) {
		out = append(out, listed{URL: m[2], Marker: embeds.Text(m[1])})
	}
	return out
}

func parseSitemap(xml string) []string {
	var out []string
	for _, m := range locRe.FindAllStringSubmatch(xml, -1) {
		out = append(out, m[1])
	}
	return out
}

func idOf(u string) string {
	if m := idInURLRe.FindStringSubmatch(u); m != nil {
		return m[1]
	}
	return ""
}
