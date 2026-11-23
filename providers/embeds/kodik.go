package embeds

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

// Kodik — плеер kodikplayer.com.
//
// Цепочка (сверено 2026-09-16):
//  1. страница iframe: подписанные параметры (urlParams), текущее видео
//     (vInfo), списки озвучек, сезонов и серий;
//  2. POST на путь, спрятанный в JS плеера как atob("L2Z0b3I=") (/ftor):
//     ссылки по качествам, закодированные сдвигом букв и base64;
//  3. раскодированная ссылка — HLS на *.solodcdn.com, заголовки не нужны.
//
// Страница iframe отвечает только российскому (или СНГ) адресу: из
// Нидерландов — «Видео запрещено к просмотру в данной стране». Поэтому
// площадке с Kodik нужен свой маршрут наружу, а не общий VPN.
type Kodik struct {
	c *Client

	mu    sync.Mutex
	paths map[string]string // адрес JS плеера -> путь POST
}

func NewKodik(c *Client) *Kodik { return &Kodik{c: c, paths: map[string]string{}} }

// KodikTranslation — озвучка (или субтитры) у Kodik.
type KodikTranslation struct {
	ID        string
	Title     string
	Type      string // voice | subtitles
	MediaType string // serial | video
	MediaID   string
	MediaHash string
	// EpisodeCount — «1069-1178» или «11»: какие серии есть у озвучки.
	EpisodeCount string
	Selected     bool
}

// KodikEpisode — серия в сезоне.
type KodikEpisode struct {
	Season int
	// Number — номер из подписи («5 серия»); дробные («1022.5 серия»)
	// платформе не нужны и в список не попадают.
	Number int
	ID     string
	Hash   string
	// Other — серии нет у выбранной озвучки, Kodik подставил другую.
	Other      bool
	OtherTitle string
}

// KodikPage — разобранная страница iframe.
type KodikPage struct {
	URL          string
	Params       map[string]string
	VType        string
	VID          string
	VHash        string
	JS           string
	Translations []KodikTranslation
	Episodes     []KodikEpisode
	// Skips — разметка пропуска текущего видео (vInfo): у каждой серии
	// своя, на странице сериала — только у той серии, что открыта.
	Skips []Span
}

// ErrGeoBlocked — Kodik не показывает видео в стране, откуда пришёл запрос.
// Это не поломка площадки, а неверный маршрут наружу — отдельной ошибкой,
// чтобы в журнале было видно именно это.
var ErrGeoBlocked = fmt.Errorf("kodik: видео запрещено в стране выхода: %w", kernel.ErrUnavailable)

var (
	kodikParamsRe = regexp.MustCompile(`var urlParams = '(\{[^']*\})'`)
	kodikVInfoRe  = regexp.MustCompile(`vInfo\.(type|hash|id) = '([^']*)'`)
	kodikJSRe     = regexp.MustCompile(`src="(/assets/js/app\.[a-z_]+\.[0-9a-f]+\.js)"`)
	kodikPostRe   = regexp.MustCompile(`type:"POST",url:atob\("([A-Za-z0-9+/=]+)"\)`)
	optionRe      = regexp.MustCompile(`(?s)<option(.*?)>`)
	seasonDivRe   = regexp.MustCompile(`(?s)<div class="season-(\d+)">(.*?)</div>`)
	episodeNumRe  = regexp.MustCompile(`^\s*(\d+)\s*серия`)
	kodikHourRe   = regexp.MustCompile(`:(\d{10})/`)
	// parseSkipButton("00:00-01:51,22:53-24:37", "anime") — сверено 03.10.2026
	// на страницах /serial и /seria; kodikwrapper ищет и вариант на «s».
	kodikSkipRe = regexp.MustCompile(`parseSkipButtons?\("([^"]*)"`)
	// var translationId = 3266; var translationTitle = "Panzu.info";
	kodikTrIDRe    = regexp.MustCompile(`var translationId = (\d+);`)
	kodikTrTitleRe = regexp.MustCompile(`var translationTitle = "([^"]*)";`)
)

// ParseKodikPage разбирает страницу iframe.
func ParseKodikPage(page string) (KodikPage, error) {
	if strings.Contains(page, "запрещено к просмотру") || strings.Contains(page, "запрещен в вашей стране") {
		return KodikPage{}, ErrGeoBlocked
	}
	m := kodikParamsRe.FindStringSubmatch(page)
	if m == nil {
		return KodikPage{}, fmt.Errorf("kodik: на странице нет urlParams: %w", kernel.ErrUnavailable)
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(m[1]), &params); err != nil {
		return KodikPage{}, fmt.Errorf("kodik: urlParams: %w", kernel.ErrUnavailable)
	}
	p := KodikPage{Params: map[string]string{}}
	for k, v := range params {
		if s, ok := v.(string); ok {
			p.Params[k] = s
		}
	}
	for _, v := range kodikVInfoRe.FindAllStringSubmatch(page, -1) {
		switch v[1] {
		case "type":
			p.VType = v[2]
		case "hash":
			p.VHash = v[2]
		case "id":
			p.VID = v[2]
		}
	}
	if js := kodikJSRe.FindStringSubmatch(page); js != nil {
		p.JS = js[1]
	}
	if m := kodikSkipRe.FindStringSubmatch(page); m != nil {
		p.Skips = ParseSpans(m[1])
	}

	for _, box := range []string{`<div class="serial-translations-box">`, `<div class="movie-translations-box">`} {
		for _, opt := range options(section(page, box)) {
			a := Attrs(opt)
			p.Translations = append(p.Translations, KodikTranslation{
				ID: a["data-id"], Title: a["data-title"], Type: a["data-translation-type"],
				MediaType: a["data-media-type"], MediaID: a["data-media-id"], MediaHash: a["data-media-hash"],
				EpisodeCount: a["data-episode-count"],
				Selected:     strings.Contains(opt, "selected="),
			})
		}
	}

	// Единственная озвучка: переключателя нет, и она названа только в
	// переменных страницы (сверено 04.10.2026 на /video/ у jutsu-anime.org). Без
	// неё у такого видео не было бы ни одного варианта, хотя оно играет.
	if len(p.Translations) == 0 && p.VID != "" {
		if id := kodikTrIDRe.FindStringSubmatch(page); id != nil {
			tr := KodikTranslation{ID: id[1], Type: "voice",
				MediaType: p.VType, MediaID: p.VID, MediaHash: p.VHash, Selected: true}
			if t := kodikTrTitleRe.FindStringSubmatch(page); t != nil {
				tr.Title = t[1]
			}
			if strings.Contains(strings.ToLower(tr.Title), "субтитр") {
				tr.Type = "subtitles"
			}
			p.Translations = []KodikTranslation{tr}
		}
	}

	// Серии по сезонам лежат в .series-options; у сериала из одного сезона
	// его нет, и серии — только в .serial-series-box текущего сезона.
	if i := strings.Index(page, `<div class="series-options">`); i >= 0 {
		for _, sm := range seasonDivRe.FindAllStringSubmatch(page[i:], -1) {
			season, _ := strconv.Atoi(sm[1])
			p.Episodes = append(p.Episodes, episodes(season, options(sm[2]))...)
		}
	} else if box := section(page, `<div class="serial-series-box">`); box != "" {
		season := 1
		for _, opt := range options(section(page, `<div class="serial-seasons-box">`)) {
			if strings.Contains(opt, "selected=") {
				season, _ = strconv.Atoi(Attrs(opt)["value"])
			}
		}
		p.Episodes = episodes(season, options(box))
	}
	return p, nil
}

// section — содержимое первого <select> после маркера.
func section(page, marker string) string {
	i := strings.Index(page, marker)
	if i < 0 {
		return ""
	}
	rest := page[i:]
	j := strings.Index(rest, "</select>")
	if j < 0 {
		return ""
	}
	return rest[:j]
}

func options(fragment string) []string {
	var out []string
	for _, m := range optionRe.FindAllStringSubmatch(fragment, -1) {
		out = append(out, m[1])
	}
	return out
}

func episodes(season int, opts []string) []KodikEpisode {
	var out []KodikEpisode
	for _, opt := range opts {
		a := Attrs(opt)
		n := episodeNumRe.FindStringSubmatch(a["data-title"])
		if n == nil {
			continue
		}
		num, _ := strconv.Atoi(n[1])
		out = append(out, KodikEpisode{
			Season: season, Number: num, ID: a["data-id"], Hash: a["data-hash"],
			Other: a["data-other-translation"] == "true", OtherTitle: a["data-translation-title"],
		})
	}
	return out
}

// Page открывает iframe. referer — страница площадки, встроившей плеер:
// подписи в urlParams выдаются под неё.
func (k *Kodik) Page(ctx context.Context, iframeURL, referer string) (KodikPage, error) {
	resp, err := k.c.Get(ctx, iframeURL, map[string]string{"Referer": referer, "Accept": "text/html"})
	if err != nil {
		return KodikPage{}, err
	}
	p, perr := ParseKodikPage(resp.Text())
	if perr != nil {
		if resp.Status != 200 && perr != ErrGeoBlocked {
			return KodikPage{}, statusErr("kodik: iframe", resp.Status)
		}
		return KodikPage{}, perr
	}
	p.URL = resp.URL.String()
	return p, nil
}

// TranslationPage открывает iframe одной озвучки.
//
// Переключатель самого плеера с параметрами площадки отдаёт ту же
// «смешанную» страницу, где недостающие серии добиты другой озвучкой.
// Честный список серий одной озвучки даёт только её собственный адрес с
// only_translations (сверено).
func (k *Kodik) TranslationPage(ctx context.Context, origin string, tr KodikTranslation, referer string) (KodikPage, error) {
	u := fmt.Sprintf("%s/%s/%s/%s/720p?only_translations=%s", origin,
		url.PathEscape(tr.MediaType), url.PathEscape(tr.MediaID), url.PathEscape(tr.MediaHash),
		url.QueryEscape(tr.ID))
	return k.Page(ctx, u, referer)
}

// Stream выпрашивает ссылку на видео (серию или фильм) и выбирает качество
// не выше maxHeight (0 — наибольшее).
func (k *Kodik) Stream(ctx context.Context, page KodikPage, typ, id, hash string, maxHeight int) (Stream, error) {
	origin := "https://kodikplayer.com"
	if u, err := url.Parse(page.URL); err == nil && u.Host != "" {
		origin = u.Scheme + "://" + u.Host
	}
	path := k.postPath(ctx, origin, page.JS)
	form := url.Values{
		"d": {page.Params["d"]}, "d_sign": {page.Params["d_sign"]},
		"pd": {page.Params["pd"]}, "pd_sign": {page.Params["pd_sign"]},
		"ref": {unescape(page.Params["ref"])}, "ref_sign": {page.Params["ref_sign"]},
		"bad_user": {"false"}, "cdn_is_working": {"true"},
		"type": {typ}, "id": {id}, "hash": {hash}, "info": {"{}"},
	}
	resp, err := k.c.PostForm(ctx, origin+path, form, map[string]string{
		"X-Requested-With": "XMLHttpRequest", "Origin": origin, "Referer": page.URL,
		"Accept": "application/json, text/javascript, */*; q=0.01",
	})
	if err != nil {
		return Stream{}, err
	}
	if resp.Status != 200 {
		return Stream{}, statusErr("kodik: ссылки", resp.Status)
	}
	st, err := parseKodikLinks(resp.Body, maxHeight, time.Now())
	if err != nil {
		return Stream{}, err
	}
	// Разметка на странице — у её собственного видео. Чужую серию той же
	// озвучки она не описывает: у той своя страница (см. Seria).
	if id == page.VID && hash == page.VHash {
		st.Skips = page.Skips
	}
	return st, nil
}

// Seria открывает страницу одной серии: разметка пропуска у Kodik своя на
// каждую серию и лежит только там. tr — озвучка: без only_translations
// Kodik отдал бы «смешанную» страницу.
func (k *Kodik) Seria(ctx context.Context, origin, id, hash, tr, referer string) (KodikPage, error) {
	u := fmt.Sprintf("%s/seria/%s/%s/720p", origin, url.PathEscape(id), url.PathEscape(hash))
	if tr != "" {
		u += "?only_translations=" + url.QueryEscape(tr)
	}
	return k.Page(ctx, u, referer)
}

func parseKodikLinks(body []byte, maxHeight int, now time.Time) (Stream, error) {
	var out struct {
		Links map[string][]struct {
			Src string `json:"src"`
		} `json:"links"`
	}
	if err := json.Unmarshal(body, &out); err != nil || len(out.Links) == 0 {
		return Stream{}, fmt.Errorf("kodik: ответ без ссылок: %w", kernel.ErrUnavailable)
	}
	type link struct {
		h   int
		url string
	}
	var links []link
	for q, list := range out.Links {
		h, err := strconv.Atoi(q)
		if err != nil || len(list) == 0 {
			continue
		}
		u, err := DecodeKodikSrc(list[0].Src)
		if err != nil {
			continue
		}
		links = append(links, link{h, absURL(u)})
	}
	if len(links) == 0 {
		return Stream{}, fmt.Errorf("kodik: ссылки не раскодированы: %w", kernel.ErrUnavailable)
	}
	sort.Slice(links, func(i, j int) bool { return links[i].h > links[j].h })
	best := links[0]
	for _, l := range links {
		if maxHeight <= 0 || l.h <= maxHeight {
			best = l
			break
		}
	}
	heights := make([]int, 0, len(links))
	for _, l := range links {
		heights = append(heights, l.h)
	}
	return Stream{
		Protocol:       "HLS",
		URL:            best.url,
		Headers:        map[string]string{"User-Agent": UserAgent},
		AllowedOrigins: []string{OriginOf(best.url)},
		// Метка часа в пути живёт порядка полусуток, но что именно она
		// означает, площадка не говорит. Берём с запасом: протухший тикет
		// обновится сам, а вот ссылка, которой верят дольше срока, — нет.
		ExpiresAt: kodikExpiry(best.url, now),
		Heights:   heights,
	}, nil
}

func kodikExpiry(u string, now time.Time) time.Time {
	limit := now.Add(6 * time.Hour)
	if m := kodikHourRe.FindStringSubmatch(u); m != nil {
		if t, err := time.Parse("2006010215", m[1]); err == nil && t.After(now) && t.Before(limit) {
			return t
		}
	}
	return limit
}

// postPath — путь запроса ссылок. Он спрятан в JS плеера и однажды уже
// менялся (/gvi, /vdu, /ftor), поэтому читается оттуда и запоминается на
// версию скрипта.
func (k *Kodik) postPath(ctx context.Context, origin, js string) string {
	const fallback = "/ftor"
	if js == "" {
		return fallback
	}
	k.mu.Lock()
	p, ok := k.paths[js]
	k.mu.Unlock()
	if ok {
		return p
	}
	p = fallback
	if resp, err := k.c.Get(ctx, origin+js, map[string]string{"Referer": origin + "/"}); err == nil && resp.Status == 200 {
		if m := kodikPostRe.FindSubmatch(resp.Body); m != nil {
			if b, err := base64.StdEncoding.DecodeString(string(m[1])); err == nil && strings.HasPrefix(string(b), "/") {
				p = string(b)
			}
		}
	}
	k.mu.Lock()
	k.paths[js] = p
	k.mu.Unlock()
	return p
}

// DecodeKodikSrc раскодирует ссылку: сдвиг латинских букв, затем base64.
// Сдвиг менялся (13, теперь 18), поэтому при неудаче перебираются все.
func DecodeKodikSrc(src string) (string, error) {
	if strings.Contains(src, "//") {
		return src, nil
	}
	shifts := []int{18}
	for s := 0; s < 26; s++ {
		if s != 18 {
			shifts = append(shifts, s)
		}
	}
	for _, s := range shifts {
		t := caesar(src, s)
		if pad := len(t) % 4; pad != 0 {
			t += strings.Repeat("=", 4-pad)
		}
		b, err := base64.StdEncoding.DecodeString(t)
		if err != nil {
			continue
		}
		out := string(b)
		if strings.HasPrefix(out, "//") || strings.HasPrefix(out, "http") {
			return out, nil
		}
	}
	return "", fmt.Errorf("kodik: ссылка не раскодирована: %w", kernel.ErrUnavailable)
}

func caesar(s string, shift int) string {
	b := []byte(s)
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z':
			b[i] = 'a' + (c-'a'+byte(shift))%26
		case c >= 'A' && c <= 'Z':
			b[i] = 'A' + (c-'A'+byte(shift))%26
		}
	}
	return string(b)
}

func unescape(s string) string {
	if u, err := url.QueryUnescape(s); err == nil {
		return u
	}
	return s
}
