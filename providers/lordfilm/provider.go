// Package lordfilm — провайдер площадки «ЛордФильм» (lordtvserials.ru).
//
// Сайт на DataLife Engine, только сериалы, страница на сезон. Видео у него
// своего нет: на странице стоит плеер балансера Alloha, и всё остальное —
// метаданные, серии, озвучки, поток — берётся у балансера (embeds.Alloha).
// Отсюда и фильмы: сайт их не показывает, но у балансера они есть, и тайтлы
// каталога находятся у него по номеру Кинопоиска или IMDb (Lookup).
//
// Устройство, сверенное 2026-09-22:
//   - элемент площадки — произведение у балансера (token_movie), а не
//     страница сезона: у всех сезонов сериала token_movie один;
//   - карта сайта полная (~7,5 тыс. страниц сезонов, ~3,5 тыс. сериалов);
//     свежее — лента главной, отсортированная по обновлению, с отметкой
//     «N сезон M серия» на карточке;
//   - токен партнёра стоит в адресе плеера на каждой странице и берётся
//     оттуда; встроенный — запас на случай, если сайт недоступен;
//   - на части страниц вместо Alloha — Kodik; такие пропускаются;
//   - всё отвечает российскому адресу напрямую, VPN не нужен.
package lordfilm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/niazleushkin/kino/internal/domain/catalog"
	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// ProviderID — идентификатор в реестре и в external_refs.
const ProviderID = "lordfilm"

const (
	siteURL = "https://www.lordtvserials.ru"
	apiURL  = "https://api.alloha.tv"
)

// defaultToken — запасной токен партнёра, пока сайт не отдал свой. В исходниках
// пуст: токен чужой, и в публичном коде ему не место. Подставляется при сборке:
//
//	-ldflags "-X github.com/niazleushkin/kino/providers/lordfilm.defaultToken=…"
//
// (LORDFILM_ALLOHA_DEFAULT_TOKEN у deploy/Dockerfile и build-bins.sh). Пусто —
// токен берётся со страницы сайта при первой проверке площадки.
var defaultToken = ""

// tokenEvery — как часто сверять токен партнёра со страницей сайта.
const tokenEvery = 24 * time.Hour

// freshPages — сколько страниц ленты главной смотреть при обходе по
// изменениям. По 18 карточек; за полчаса между проходами сайт обновляет
// меньше.
const freshPages = 3

type Provider struct {
	c      *embeds.Client
	alloha *embeds.Alloha
	site   string

	titles *embeds.Cache[string, embeds.AllohaTitle]
	pages  *embeds.Cache[string, sitePage]

	mu      sync.Mutex
	markers map[string]string
	tokenAt time.Time
	pinned  bool
}

// New: hc приходит снаружи — маршрут наружу выбирает композиционный корень.
// token — токен партнёра из настроек; пусто — со страниц сайта.
func New(hc *http.Client, token string) *Provider {
	return newProvider(hc, token, siteURL, apiURL)
}

func newProvider(hc *http.Client, token, site, api string) *Provider {
	c := embeds.NewClient(hc, 0)
	// Сайт — вежливо, как и другие площадки без API. API балансера
	// рассчитано на то, что его дёргает каждая открытая страница у тысяч
	// сайтов; плеер — тем более, и пауза там только замедлила бы тикет.
	c.SetHostGap(hostOf(site), 400*time.Millisecond)
	c.SetHostGap(hostOf(api), 100*time.Millisecond)
	p := &Provider{
		c:       c,
		site:    site,
		titles:  embeds.NewCache[string, embeds.AllohaTitle](15*time.Minute, 5000),
		pages:   embeds.NewCache[string, sitePage](15*time.Minute, 500),
		markers: map[string]string{},
	}
	if token != "" {
		p.pinned = true
	} else {
		token = defaultToken
	}
	p.alloha = embeds.NewAlloha(c, api, token)
	return p
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Hostname()
}

func (p *Provider) Describe(ctx context.Context) (dp.Descriptor, error) {
	// Сборка без запасного токена и пустые настройки: сначала токен со
	// страницы сайта, иначе балансеру нечего предъявить.
	if p.alloha.Token() == "" {
		p.refreshToken(ctx)
		if p.alloha.Token() == "" {
			return dp.Descriptor{}, fmt.Errorf("lordfilm: нет токена партнёра балансера: сайт его не отдал, LORDFILM_ALLOHA_TOKEN пуст: %w", kernel.ErrUnavailable)
		}
	}
	// Живость — самим балансером: без него площадка бесполезна, а сайт
	// нужен только обходу.
	if _, err := p.alloha.Lookup(ctx, "kp", "301"); err != nil {
		return dp.Descriptor{}, fmt.Errorf("lordfilm: балансер не отвечает: %w", err)
	}
	p.refreshToken(ctx)
	return dp.Descriptor{
		APIMajor:        dp.APIMajor,
		ProviderID:      ProviderID,
		ProviderVersion: "0.1.0",
		Name:            "ЛордФильм",
		Capabilities: []dp.Capability{
			dp.CapSearch, dp.CapSyncDelta, dp.CapHLS, dp.CapVariants, dp.CapLookup, dp.CapSubtitles,
			dp.CapVoices, dp.CapPagedCatalog,
		},
	}, nil
}

// refreshToken сверяет токен партнёра с плеером на свежей странице сайта.
// Отказ сайта не мешает: остаётся прежний токен.
func (p *Provider) refreshToken(ctx context.Context) {
	p.mu.Lock()
	due := !p.pinned && time.Since(p.tokenAt) > tokenEvery
	if due {
		p.tokenAt = time.Now()
	}
	p.mu.Unlock()
	if !due {
		return
	}
	lst, err := p.listing(ctx, p.site+"/")
	if err != nil {
		return
	}
	for _, it := range lst {
		if _, err := p.page(ctx, it.URL); err == nil {
			return
		}
	}
}

// page — страница сезона. Токен партнёра со страницы запоминается.
func (p *Provider) page(ctx context.Context, u string) (sitePage, error) {
	if pg, ok := p.pages.Get(u); ok {
		return pg, nil
	}
	resp, err := p.c.Get(ctx, u, map[string]string{"Accept": "text/html"})
	if err != nil {
		return sitePage{}, err
	}
	if resp.Status != 200 {
		return sitePage{}, fmt.Errorf("lordfilm: %s: HTTP %d: %w", u, resp.Status, statusKind(resp.Status))
	}
	pg, ok := parseSitePage(resp.Text())
	if !ok {
		return sitePage{}, fmt.Errorf("lordfilm: %s не разобрана: %w", u, kernel.ErrNotFound)
	}
	if pg.Token != "" && !p.pinned && pg.Token != p.alloha.Token() {
		p.alloha.SetToken(pg.Token)
	}
	p.pages.Put(u, pg)
	return pg, nil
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

// title — произведение у балансера по его token_movie.
func (p *Provider) title(ctx context.Context, token string) (embeds.AllohaTitle, error) {
	if t, ok := p.titles.Get(token); ok {
		return t, nil
	}
	t, err := p.alloha.Lookup(ctx, "token_movie", token)
	if err != nil {
		return embeds.AllohaTitle{}, err
	}
	p.titles.Put(token, t)
	return t, nil
}

func (p *Provider) Title(ctx context.Context, ref kernel.ProviderRef) (dp.Title, error) {
	t, err := p.title(ctx, ref.ItemID)
	if err != nil {
		return dp.Title{}, err
	}
	return toTitle(t), nil
}

func toTitle(t embeds.AllohaTitle) dp.Title {
	kind := "movie"
	if t.Serial() {
		kind = "series"
	}
	title := t.Name
	if t.Original != "" && !strings.EqualFold(t.Original, t.Name) {
		// Та же форма, что у kinopub: «Русское / Original».
		title = t.Name + " / " + t.Original
	}
	if title == "" {
		title = t.Original
	}
	imdb := t.IMDB
	if imdb != "" && !strings.HasPrefix(imdb, "tt") {
		imdb = "tt" + imdb
	}
	return dp.Title{
		Ref:       kernel.ProviderRef{ProviderID: ProviderID, ItemID: t.TokenMovie},
		Kind:      kind,
		IMDB:      imdb,
		Kinopoisk: t.KP,
		Title:     title,
		Original:  t.Original,
		AltTitles: t.Alternative,
		Year:      t.Year,
		Plot:      t.Description,
		Genres:    t.Genres,
		Countries: t.Countries,
		Poster:    t.Poster,
	}
}

// searchLimit — сколько сериалов с сайта открывать за один живой поиск:
// на каждый — страница и запрос к балансеру.
const searchLimit = 5

// Search — поиск по названию, в два шага.
//
// Сначала сайт: его поиск находит сериалы по-русски точно. Потом балансер:
// он отвечает одним, самым похожим произведением — так находятся и фильмы,
// которых на сайте нет. Но одноимённых произведений бывает несколько
// («Эта чёртова любовь» у балансера — индийский фильм 2019 года, а на сайте —
// корейский сериал 2026-го), поэтому балансер — только вторым. Непохожее на
// запрос отбрасывается: живой поиск кладёт находки в каталог, и случайный
// тайтл по опечатке там не нужен.
func (p *Provider) Search(ctx context.Context, query string, limit int) ([]dp.Title, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	if limit <= 0 || limit > searchLimit {
		limit = searchLimit
	}
	var out []dp.Title
	seen := map[string]bool{}
	siteErr := p.searchSite(ctx, q, limit, func(t embeds.AllohaTitle) {
		seen[t.TokenMovie] = true
		out = append(out, toTitle(t))
	})
	t, err := p.alloha.Lookup(ctx, "name", q)
	switch {
	case err == nil:
		if !seen[t.TokenMovie] && nameMatches(q, t) {
			p.titles.Put(t.TokenMovie, t)
			out = append(out, toTitle(t))
		}
	case len(out) == 0 && !isNotFound(err):
		return nil, err
	}
	if len(out) == 0 && siteErr != nil && !isNotFound(siteErr) {
		return nil, siteErr
	}
	return out, nil
}

// searchSite — сериалы из поиска сайта, по одному на сериал.
func (p *Provider) searchSite(ctx context.Context, q string, limit int, fn func(embeds.AllohaTitle)) error {
	v := url.Values{"do": {"search"}, "subaction": {"search"}, "story": {q}}
	lst, err := p.listing(ctx, p.site+"/index.php?"+v.Encode())
	if err != nil {
		return err
	}
	shows := map[string]bool{}
	tokens := map[string]bool{}
	for _, it := range lst {
		if len(tokens) >= limit {
			break
		}
		key := showKey(it.URL)
		if shows[key] {
			continue
		}
		shows[key] = true
		pg, err := p.page(ctx, it.URL)
		if err != nil || pg.TokenMovie == "" || tokens[pg.TokenMovie] {
			continue
		}
		t, err := p.title(ctx, pg.TokenMovie)
		if err != nil {
			continue
		}
		tokens[pg.TokenMovie] = true
		fn(t)
	}
	return nil
}

// nameMatches — запрос целиком входит в одно из названий.
func nameMatches(q string, t embeds.AllohaTitle) bool {
	key := catalog.NormalizeName(q)
	if key == "" {
		return false
	}
	for _, n := range append([]string{t.Name, t.Original}, t.Alternative...) {
		if n != "" && strings.Contains(catalog.NormalizeName(n), key) {
			return true
		}
	}
	return false
}

// Lookup — произведение по номеру Кинопоиска, а без него — IMDb.
func (p *Provider) Lookup(ctx context.Context, ids dp.ExternalIDs) (dp.Title, error) {
	var lastErr error = fmt.Errorf("lordfilm: номеров нет: %w", kernel.ErrNotFound)
	for _, k := range []struct{ key, val string }{{"kp", ids.Kinopoisk}, {"imdb", ids.IMDB}} {
		if k.val == "" {
			continue
		}
		t, err := p.alloha.Lookup(ctx, k.key, k.val)
		if err != nil {
			lastErr = err
			if isNotFound(err) {
				continue
			}
			return dp.Title{}, err
		}
		p.titles.Put(t.TokenMovie, t)
		return toTitle(t), nil
	}
	return dp.Title{}, lastErr
}

func isNotFound(err error) bool { return errors.Is(err, kernel.ErrNotFound) }

// ChangedSince обходит каталог балансера (catalog.go), а если API не отдаёт
// списков — сериалы сайта.
func (p *Provider) ChangedSince(ctx context.Context, since time.Time, fn func(dp.Title) error) error {
	err := p.walkAPI(ctx, since, fn)
	if errors.Is(err, errNoLists) {
		return p.walkSite(ctx, since, fn)
	}
	return err
}

// walkSite обходит сериалы сайта.
//
// Дат у страниц нет, поэтому «с момента since» здесь означает: полный обход
// по карте сайта, если since нулевое, иначе — только сериалы из первых
// страниц ленты главной, у которых сменилась отметка серии.
func (p *Provider) walkSite(ctx context.Context, since time.Time, fn func(dp.Title) error) error {
	var urls []string
	if since.IsZero() {
		full, err := p.fullList(ctx)
		if err != nil {
			return err
		}
		urls = full
	} else {
		urls = p.freshList(ctx)
	}
	shows := map[string]bool{}
	tokens := map[string]bool{}
	for _, u := range urls {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Сезоны одного сериала — один token_movie: достаточно одной
		// страницы на сериал.
		key := showKey(u)
		if shows[key] {
			continue
		}
		shows[key] = true
		pg, err := p.page(ctx, u)
		if err != nil || pg.TokenMovie == "" || tokens[pg.TokenMovie] {
			// Одна битая страница не должна рвать весь обход.
			continue
		}
		tokens[pg.TokenMovie] = true
		t, err := p.title(ctx, pg.TokenMovie)
		if err != nil {
			continue
		}
		if err := fn(toTitle(t)); err != nil {
			return err
		}
	}
	return nil
}

// maxListingPages — потолок ленты при полном обходе: сейчас в ней ~320
// страниц, и тысяча — это уже не лента, а ошибка разбора пагинации.
const maxListingPages = 1000

// fullList — все страницы сезонов: вся лента и карта сайта.
//
// Ни одна из них не полна сама по себе. Карта отстаёт на недели (свежего
// сериала в ней нет), а лента сортирована по обновлению: вышедший целиком
// сериал за день-два уезжает за первые страницы — «Эта чёртова любовь»
// так и не попала в первый обход, стоя на 11-й. Поэтому лента проходится
// целиком (~320 страниц, пара минут), а карта добавляет то, чего в ленте нет.
func (p *Provider) fullList(ctx context.Context) ([]string, error) {
	var urls []string
	first, last, err := p.listingPage(ctx, p.listingURL(1))
	if err != nil {
		return nil, err
	}
	for _, l := range first {
		urls = append(urls, l.URL)
	}
	if last > maxListingPages {
		last = maxListingPages
	}
	for page := 2; page <= last; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lst, _, err := p.listingPage(ctx, p.listingURL(page))
		if err != nil || len(lst) == 0 {
			// Страница за краем или сбой — остальное доберёт карта сайта.
			break
		}
		for _, l := range lst {
			urls = append(urls, l.URL)
		}
	}
	resp, err := p.c.Get(ctx, p.site+"/sitemap.xml", nil)
	switch {
	case err == nil && resp.Status == 200:
		urls = append(urls, parseSitemap(resp.Text())...)
	case len(urls) == 0 && err != nil:
		return nil, err
	case len(urls) == 0:
		return nil, fmt.Errorf("lordfilm: карта сайта HTTP %d: %w", resp.Status, statusKind(resp.Status))
	}
	return urls, nil
}

func (p *Provider) listingURL(page int) string {
	if page <= 1 {
		return p.site + "/"
	}
	return p.site + "/page/" + strconv.Itoa(page) + "/"
}

func (p *Provider) freshList(ctx context.Context) []string {
	var items []listed
	for page := 1; page <= freshPages; page++ {
		lst, err := p.listing(ctx, p.listingURL(page))
		if err != nil {
			break
		}
		items = append(items, lst...)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, it := range items {
		if prev, ok := p.markers[it.URL]; ok && prev == it.Marker {
			continue
		}
		p.markers[it.URL] = it.Marker
		// Вышла серия — перечитать и сохранённое у балансера.
		if pg, ok := p.pages.Get(it.URL); ok {
			p.titles.Delete(pg.TokenMovie)
		}
		out = append(out, it.URL)
	}
	if len(p.markers) > 5000 {
		p.markers = map[string]string{}
	}
	return out
}

func (p *Provider) listing(ctx context.Context, u string) ([]listed, error) {
	lst, _, err := p.listingPage(ctx, u)
	return lst, err
}

// listingPage — карточки страницы ленты и номер её последней страницы.
func (p *Provider) listingPage(ctx context.Context, u string) ([]listed, int, error) {
	resp, err := p.c.Get(ctx, u, map[string]string{"Accept": "text/html"})
	if err != nil {
		return nil, 0, err
	}
	if resp.Status != 200 {
		return nil, 0, fmt.Errorf("lordfilm: %s HTTP %d: %w", u, resp.Status, statusKind(resp.Status))
	}
	doc := resp.Text()
	return parseListing(doc), lastPage(doc), nil
}
