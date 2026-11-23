// Package animegofr — провайдер площадки animego.fr.
//
// Это клон AnimeGO на DataLife Engine, не путать с animego.me: каталоги
// разные. API у площадки нет, всё берётся со страниц. Видео площадка не
// хранит — на странице встроены плееры CDNVideoHub (по номеру MyAnimeList)
// и Kodik, и поток добывается через них (пакет embeds).
//
// Устройство, сверенное 2026-09-16:
//   - каждый сезон — отдельная страница «Название N сезон»;
//   - из внешних идентификаторов есть только номер MAL (у плеера CVH);
//   - карта сайта полная, но не обновляется; свежее — в блоке «Последние
//     обновленные» на главной и в разделе /ongoing/;
//   - Kodik отвечает только российскому адресу, CVH подписывает ссылку под
//     адрес и браузер резолва — площадке нужен свой маршрут наружу;
//   - рекламы внутри потоков нет: она только в веб-плеерах, которые мы не
//     используем.
package animegofr

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// ProviderID — идентификатор в реестре и в external_refs.
const ProviderID = "animego_fr"

const base = "https://animego.fr"

// kodikOrigin — адрес плеера Kodik, у которого площадка встраивает iframe.
const kodikOrigin = "https://kodikplayer.com"

// cvhPub — номер animego.fr у CDNVideoHub; со страницы берётся свой, это
// запас на случай, если атрибут пропадёт.
const cvhPub = "2179"

type Provider struct {
	c     *embeds.Client
	kodik *embeds.Kodik
	cvh   *embeds.CVH

	pages     *embeds.Cache[string, titlePage]
	playlists *embeds.Cache[string, embeds.CVHPlaylist]
	kodikPg   *embeds.Cache[string, embeds.KodikPage]
	kodikErr  *embeds.Cache[string, error]

	// markers — последняя виденная отметка серии у тайтла в списках. По
	// ней обход открывает только тайтлы, где что-то вышло. В памяти: после
	// перезапуска один лишний проход по спискам ничего не стоит.
	mu      sync.Mutex
	markers map[string]string
}

// New: hc приходит снаружи — маршрут наружу выбирает композиционный корень.
func New(hc *http.Client) *Provider {
	c := embeds.NewClient(hc, 400*time.Millisecond)
	return &Provider{
		c: c, kodik: embeds.NewKodik(c), cvh: embeds.NewCVH(c),
		pages:     embeds.NewCache[string, titlePage](15*time.Minute, 2000),
		playlists: embeds.NewCache[string, embeds.CVHPlaylist](10*time.Minute, 500),
		kodikPg:   embeds.NewCache[string, embeds.KodikPage](10*time.Minute, 500),
		kodikErr:  embeds.NewCache[string, error](10*time.Minute, 500),
		markers:   map[string]string{},
	}
}

func (p *Provider) Describe(ctx context.Context) (dp.Descriptor, error) {
	// Живость — реальным запросом: площадка, которая «есть», но не
	// отвечает, хуже отсутствующей.
	resp, err := p.c.Get(ctx, base+"/", map[string]string{"Accept": "text/html"})
	if err != nil {
		return dp.Descriptor{}, err
	}
	if resp.Status != 200 {
		return dp.Descriptor{}, fmt.Errorf("animego.fr: главная HTTP %d: %w", resp.Status, kernel.ErrUnavailable)
	}
	return dp.Descriptor{
		APIMajor:        dp.APIMajor,
		ProviderID:      ProviderID,
		ProviderVersion: "0.1.0",
		Name:            "AnimeGO.fr",
		Capabilities: []dp.Capability{dp.CapSearch, dp.CapSyncDelta, dp.CapHLS, dp.CapVariants, dp.CapThumbnails,
			dp.CapVoices, dp.CapSegments},
	}, nil
}

// page — страница тайтла по номеру: адрес с любым хвостом площадка
// перенаправляет на каноничный.
func (p *Provider) page(ctx context.Context, id string) (titlePage, error) {
	if pg, ok := p.pages.Get(id); ok {
		return pg, nil
	}
	resp, err := p.c.Get(ctx, base+"/index.php?newsid="+url.QueryEscape(id), map[string]string{"Accept": "text/html"})
	if err != nil {
		return titlePage{}, err
	}
	if resp.Status != 200 {
		return titlePage{}, fmt.Errorf("animego.fr: тайтл %s: HTTP %d: %w", id, resp.Status, statusKind(resp.Status))
	}
	pg, ok := parseTitlePage(resp.Text())
	if !ok {
		return titlePage{}, fmt.Errorf("animego.fr: тайтл %s не разобран: %w", id, kernel.ErrNotFound)
	}
	p.pages.Put(id, pg)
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

func (p *Provider) Title(ctx context.Context, ref kernel.ProviderRef) (dp.Title, error) {
	pg, err := p.page(ctx, ref.ItemID)
	if err != nil {
		return dp.Title{}, err
	}
	return toTitle(pg), nil
}

func toTitle(pg titlePage) dp.Title {
	kind := "series"
	if pg.movie() {
		kind = "movie"
	}
	title := pg.Title
	if pg.Original != "" && !strings.EqualFold(pg.Original, pg.Title) {
		// Та же форма, что у kinopub: «Русское / Original». Витрина и поиск
		// по каталогу видят оба названия.
		title = pg.Title + " / " + pg.Original
	}
	return dp.Title{
		Ref:       kernel.ProviderRef{ProviderID: ProviderID, ItemID: pg.ID},
		Kind:      kind,
		MAL:       pg.MAL,
		Title:     title,
		Original:  pg.Original,
		AltTitles: pg.AltTitles,
		SeasonNo:  pg.seasonNo(),
		Year:      pg.Year,
		Plot:      pg.Plot,
		// Аниме — жанр, а не вид: так у kinopub, и так склейка отличает
		// аниме от одноимённого игрового кино.
		Genres:   append([]string{"Аниме"}, pg.Genres...),
		Poster:   pg.Poster,
		Finished: strings.EqualFold(pg.Status, "Завершён"),
	}
}

func (p *Provider) Search(ctx context.Context, query string, limit int) ([]dp.Title, error) {
	if limit <= 0 || limit > 8 {
		// Карточка поиска без года и номера MAL склейке не годится, и за
		// каждым результатом приходится открывать страницу. Больше восьми
		// за один живой поиск — уже обход, а не поиск.
		limit = 8
	}
	q := url.Values{"do": {"search"}, "subaction": {"search"}, "story": {query}}
	resp, err := p.c.Get(ctx, base+"/index.php?"+q.Encode(), map[string]string{"Accept": "text/html"})
	if err != nil {
		return nil, err
	}
	if resp.Status != 200 {
		return nil, fmt.Errorf("animego.fr: поиск HTTP %d: %w", resp.Status, statusKind(resp.Status))
	}
	var out []dp.Title
	for _, c := range parseCards(resp.Text()) {
		if len(out) >= limit {
			break
		}
		pg, err := p.page(ctx, idOf(c.URL))
		if err != nil {
			continue
		}
		out = append(out, toTitle(pg))
	}
	return out, nil
}

// ChangedSince обходит тайтлы.
//
// Дат у страниц нет, поэтому «с момента since» здесь означает: полный
// обход по карте сайта, если since нулевое, иначе — только тайтлы из
// «Последних обновлённых» и первой страницы онгоингов, у которых сменилась
// отметка последней серии.
func (p *Provider) ChangedSince(ctx context.Context, since time.Time, fn func(dp.Title) error) error {
	var urls []string
	if since.IsZero() {
		full, err := p.fullList(ctx)
		if err != nil {
			return err
		}
		urls = full
	} else {
		fresh, err := p.freshList(ctx)
		if err != nil {
			return err
		}
		urls = fresh
	}
	seen := map[string]bool{}
	for _, u := range urls {
		id := idOf(u)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if err := ctx.Err(); err != nil {
			return err
		}
		pg, err := p.page(ctx, id)
		if err != nil {
			// Одна битая страница не должна рвать весь обход.
			continue
		}
		if err := fn(toTitle(pg)); err != nil {
			return err
		}
	}
	return nil
}

func (p *Provider) fullList(ctx context.Context) ([]string, error) {
	resp, err := p.c.Get(ctx, base+"/news_pages.xml", nil)
	if err != nil {
		return nil, err
	}
	if resp.Status != 200 {
		return nil, fmt.Errorf("animego.fr: карта сайта HTTP %d: %w", resp.Status, statusKind(resp.Status))
	}
	urls := parseSitemap(resp.Text())
	// Карта сайта отстаёт на недели: свежее добираем из первых страниц
	// каталога, они отсортированы по новизне.
	for page := 1; page <= 3; page++ {
		lst, err := p.listing(ctx, fmt.Sprintf("%s/page/%d/", base, page))
		if err != nil {
			break
		}
		for _, l := range lst {
			urls = append(urls, l.URL)
		}
	}
	return urls, nil
}

func (p *Provider) freshList(ctx context.Context) ([]string, error) {
	home, err := p.c.Get(ctx, base+"/", map[string]string{"Accept": "text/html"})
	if err != nil {
		return nil, err
	}
	if home.Status != 200 {
		return nil, fmt.Errorf("animego.fr: главная HTTP %d: %w", home.Status, statusKind(home.Status))
	}
	items := parseUpdates(home.Text())
	if ongoing, err := p.listing(ctx, base+"/ongoing/"); err == nil {
		items = append(items, ongoing...)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, it := range items {
		id := idOf(it.URL)
		if prev, ok := p.markers[id]; ok && prev == it.Marker {
			continue
		}
		p.markers[id] = it.Marker
		// Свежая серия — повод перечитать и сохранённую страницу.
		p.pages.Delete(id)
		out = append(out, it.URL)
	}
	return out, nil
}

func (p *Provider) listing(ctx context.Context, u string) ([]listed, error) {
	resp, err := p.c.Get(ctx, u, map[string]string{"Accept": "text/html"})
	if err != nil {
		return nil, err
	}
	if resp.Status != 200 {
		return nil, fmt.Errorf("animego.fr: %s HTTP %d: %w", u, resp.Status, statusKind(resp.Status))
	}
	return parseCards(resp.Text()), nil
}
