package lordfilm

import (
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/niazleushkin/kino/providers/embeds"
)

// sitePage — страница сезона на сайте. Метаданные площадка берёт у API
// балансера, со страницы нужен только его плеер: token_movie ключует
// произведение, token — партнёра, которым спрашивается API.
type sitePage struct {
	URL        string
	Title      string
	TokenMovie string
	Token      string
	// Other — на странице чужой плеер (Kodik): балансера у тайтла нет.
	Other bool
}

var (
	canonicalRe  = regexp.MustCompile(`<link rel="canonical" href="([^"]+)"`)
	h1Re         = regexp.MustCompile(`(?s)<h1[^>]*>(.*?)</h1>`)
	iframeRe     = regexp.MustCompile(`<iframe[^>]*\ssrc="([^"]+)"`)
	locRe        = regexp.MustCompile(`<loc>\s*([^<\s]+)\s*</loc>`)
	cardLinkRe   = regexp.MustCompile(`<a href="([^"]+)" class="item-main__title`)
	cardLabelRe  = regexp.MustCompile(`class="item__label">([^<]*)<`)
	seasonTailRe = regexp.MustCompile(`^(.*?)-(?:sezon|sezno|season)(?:-\d+)?(.*)$`)
	pageLinkRe   = regexp.MustCompile(`/page/(\d+)/`)
)

// lastPage — номер последней страницы ленты по ссылкам пагинации. Нет
// пагинации — страница одна.
func lastPage(doc string) int {
	last := 1
	for _, m := range pageLinkRe.FindAllStringSubmatch(doc, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > last {
			last = n
		}
	}
	return last
}

func parseSitePage(doc string) (sitePage, bool) {
	var p sitePage
	if m := canonicalRe.FindStringSubmatch(doc); m != nil {
		p.URL = m[1]
	}
	if m := h1Re.FindStringSubmatch(doc); m != nil {
		t := embeds.Text(m[1])
		t = strings.TrimSuffix(t, " смотреть онлайн")
		p.Title = strings.TrimSpace(t)
	}
	for _, m := range iframeRe.FindAllStringSubmatch(doc, -1) {
		src := html.UnescapeString(m[1])
		if strings.HasPrefix(src, "//") {
			src = "https:" + src
		}
		u, err := url.Parse(src)
		if err != nil {
			continue
		}
		q := u.Query()
		if tm := q.Get("token_movie"); tm != "" {
			p.TokenMovie, p.Token = tm, q.Get("token")
			break
		}
		if strings.Contains(u.Host, "kodik") {
			p.Other = true
		}
	}
	if p.URL == "" || p.Title == "" {
		return sitePage{}, false
	}
	return p, true
}

// parseSitemap — адреса страниц сезонов из карты сайта. Разделы (со
// слешем на конце), подборки (.html) и страницы отдельных серий
// (/slug/1-seriya) не нужны: сериал целиком описывает страница сезона.
func parseSitemap(doc string) []string {
	var out []string
	for _, m := range locRe.FindAllStringSubmatch(doc, -1) {
		if seasonURL(m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

func seasonURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Path == "" || strings.HasSuffix(u.Path, "/") || strings.HasSuffix(u.Path, ".html") {
		return false
	}
	return !strings.Contains(strings.Trim(u.Path, "/"), "/")
}

// listed — карточка в ленте главной: адрес и отметка «2 сезон 5 серия».
type listed struct {
	URL    string
	Marker string
}

// parseListing — карточки ленты. Лента отсортирована по обновлению, и
// отметка серии меняется вместе с выходом новой.
func parseListing(doc string) []listed {
	var out []listed
	for _, block := range strings.Split(doc, `<div class="item item-main`)[1:] {
		m := cardLinkRe.FindStringSubmatch(block)
		if m == nil || !seasonURL(m[1]) {
			continue
		}
		it := listed{URL: m[1]}
		if l := cardLabelRe.FindStringSubmatch(block); l != nil {
			it.Marker = strings.TrimSpace(html.UnescapeString(l[1]))
		}
		out = append(out, it)
	}
	return out
}

// showKey — адрес сериала без номера сезона: «ozark-sezon-2-hd» и
// «ozark-sezon-4-hd» — один сериал, и у балансера у них один token_movie.
// Хвост после номера (год, «hd») остаётся в ключе: «bezdna-sezon-1-2026»
// и «bezdna-sezon-1» — разные сериалы.
func showKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	slug := strings.Trim(u.Path, "/")
	if m := seasonTailRe.FindStringSubmatch(slug); m != nil {
		return m[1] + m[2]
	}
	return slug
}
