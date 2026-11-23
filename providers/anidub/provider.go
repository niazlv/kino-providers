// Package anidub — провайдер площадки AniDub (online.anidub.com).
//
// Официальный сайт студии, DLE. Видео у AniDub своё: плеер на отдельном
// домене отдаёт HLS со своего CDN. У части тайтлов рядом лежит и Sibnet по
// сериям, но он отвечает 403 на любой запрос (сверено 03.10.2026 из двух
// разных сетей) — не подключён.
//
// Основной домен из России не открывается (с сервера — таймаут), зеркала
// vNN.anidub.digital открываются, но номер у них меняется. Поэтому адресов
// в настройке несколько, и площадка ходит первым, что ответил.
//
// Устройство, сверенное 2026-10-03:
//   - тайтл — номер записи DLE: /index.php?newsid={номер} уводит на адрес
//     со slug, slug меняется, номер — нет; каждый сезон — отдельная запись;
//   - внешних номеров (MAL, Shikimori) на странице нет: склейка идёт по
//     названию (русское + ромадзи), году и сезону;
//   - вкладка «ПЛЕЕР #1» — iframe index.php?v=/sNN/{хэш}&playlist; в нём
//     window.PLAYER_CONTEXT со всеми сериями (адрес, подпись, кадр);
//   - поток — vid.php?v={адрес серии}: мастер-плейлист 720p/480p на
//     *.anivids.link, подпись md5+expires на два часа (streamTtl), к адресу
//     не привязана; CDN требует Referer или Origin плеера и браузерный
//     User-Agent (с User-Agent curl — 403);
//   - карта сайта отстаёт на месяц, свежее — на ленте главной (95 страниц).
package anidub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// ProviderID — идентификатор в реестре и в external_refs.
const ProviderID = "anidub"

// DefaultSites — адреса сайта по порядку: основной и зеркало, которое
// открывается с российского адреса. Зеркала меняются — настройкой.
const DefaultSites = "https://online.anidub.com,https://v14.anidub.digital"

// freshPages — сколько страниц ленты смотрит обход по курсору: дат у
// записей в ленте нет, а за полчаса между обходами обновляется меньше
// страницы.
const freshPages = 2

// maxFeedPages — потолок ленты при полном обходе (сейчас их 95).
const maxFeedPages = 400

// mirrorTimeout — сколько ждать зеркало, за которым в списке есть другие.
// Живое отвечает за доли секунды; домен, закрытый для российского адреса,
// не отвечает вовсе.
const mirrorTimeout = 10 * time.Second

// variantID — озвучка одна, своя. Вариант нужен, чтобы плеер показал, кто
// озвучивает, и запомнил студию для других площадок.
const variantID = "anidub"

type Provider struct {
	c     *embeds.Client
	sites []string

	mu   sync.RWMutex
	site string // зеркало, которое ответило последним

	pages   *embeds.Cache[string, titlePage]
	players *embeds.Cache[string, playerPage]
}

// New: hc приходит снаружи — маршрут наружу выбирает композиционный корень.
// sites — адреса сайта через запятую, по порядку; пусто — DefaultSites.
func New(hc *http.Client, sites string) *Provider {
	if strings.TrimSpace(sites) == "" {
		sites = DefaultSites
	}
	var list []string
	for _, s := range strings.Split(sites, ",") {
		if s = strings.TrimRight(strings.TrimSpace(s), "/"); s != "" {
			list = append(list, s)
		}
	}
	// Сайт без API — вежливо, как и другие такие площадки.
	c := embeds.NewClient(hc, 400*time.Millisecond)
	return &Provider{
		c: c, sites: list, site: list[0],
		pages:   embeds.NewCache[string, titlePage](15*time.Minute, 2000),
		players: embeds.NewCache[string, playerPage](10*time.Minute, 1000),
	}
}

func (p *Provider) current() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.site
}

func (p *Provider) Describe(ctx context.Context) (dp.Descriptor, error) {
	if _, err := p.html(ctx, "/"); err != nil {
		return dp.Descriptor{}, err
	}
	return dp.Descriptor{
		APIMajor:        dp.APIMajor,
		ProviderID:      ProviderID,
		ProviderVersion: "0.1.0",
		Name:            "AniDub",
		Capabilities: []dp.Capability{
			dp.CapSearch, dp.CapSyncDelta, dp.CapHLS, dp.CapVariants, dp.CapVoices,
		},
	}, nil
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

// html — страница сайта. Зеркало, которое не отвечает, сменяется
// следующим: из России основной домен молчит, а зеркала меняют номер.
// Ответ «нет такой страницы» — ответ, а не повод идти на другое зеркало.
func (p *Provider) html(ctx context.Context, path string) (string, error) {
	first := p.current()
	order := []string{first}
	for _, s := range p.sites {
		if s != first {
			order = append(order, s)
		}
	}
	var lastErr error
	for i, site := range order {
		// Молчащий домен держал бы до таймаута клиента (минуты); если
		// есть следующее зеркало — ждём его недолго.
		actx, cancel := ctx, context.CancelFunc(func() {})
		if i < len(order)-1 {
			actx, cancel = context.WithTimeout(ctx, mirrorTimeout)
		}
		resp, err := p.c.Get(actx, site+path, map[string]string{"Accept": "text/html"})
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return "", err
			}
			lastErr = err
			continue
		}
		if resp.Status != http.StatusOK && resp.Status != http.StatusNotFound {
			lastErr = fmt.Errorf("anidub: %s%s: HTTP %d: %w", site, path, resp.Status, statusKind(resp.Status))
			continue
		}
		if site != first {
			p.mu.Lock()
			p.site = site
			p.mu.Unlock()
		}
		if resp.Status != http.StatusOK {
			return "", fmt.Errorf("anidub: %s: HTTP %d: %w", path, resp.Status, statusKind(resp.Status))
		}
		return resp.Text(), nil
	}
	return "", lastErr
}

func (p *Provider) page(ctx context.Context, id string) (titlePage, error) {
	if _, err := strconv.Atoi(id); err != nil {
		return titlePage{}, fmt.Errorf("anidub: тайтл %q: %w", id, kernel.ErrInvalidInput)
	}
	if pg, ok := p.pages.Get(id); ok {
		return pg, nil
	}
	body, err := p.html(ctx, "/index.php?newsid="+id)
	if err != nil {
		return titlePage{}, err
	}
	pg, ok := parseTitlePage(id, body)
	if !ok {
		return titlePage{}, fmt.Errorf("anidub: тайтл %s не разобран: %w", id, kernel.ErrNotFound)
	}
	p.pages.Put(id, pg)
	return pg, nil
}

// player — страница своего плеера тайтла со списком серий.
func (p *Provider) player(ctx context.Context, pg titlePage) (playerPage, error) {
	if pg.Player == "" {
		return playerPage{}, fmt.Errorf("anidub: у %s своего плеера нет: %w", pg.ID, kernel.ErrNotFound)
	}
	if pl, ok := p.players.Get(pg.Player); ok {
		return pl, nil
	}
	u, err := url.Parse(pg.Player)
	if err != nil || u.Host == "" {
		return playerPage{}, fmt.Errorf("anidub: адрес плеера %q: %w", pg.Player, kernel.ErrUnavailable)
	}
	resp, err := p.c.Get(ctx, pg.Player, map[string]string{
		"Accept": "text/html", "Referer": p.current() + "/index.php?newsid=" + pg.ID,
	})
	if err != nil {
		return playerPage{}, err
	}
	if resp.Status != http.StatusOK {
		return playerPage{}, fmt.Errorf("anidub: плеер HTTP %d: %w", resp.Status, statusKind(resp.Status))
	}
	pl, ok := parsePlayer(u.Scheme+"://"+u.Host, resp.Text())
	if !ok {
		return playerPage{}, fmt.Errorf("anidub: плеер %s не разобран: %w", pg.ID, kernel.ErrUnavailable)
	}
	p.players.Put(pg.Player, pl)
	return pl, nil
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
	if pg.Movie {
		kind = "movie"
	}
	title := pg.Title
	if pg.Original != "" && !strings.EqualFold(pg.Original, pg.Title) {
		title += " / " + pg.Original
	}
	return dp.Title{
		Ref:      kernel.ProviderRef{ProviderID: ProviderID, ItemID: pg.ID},
		Kind:     kind,
		Title:    title,
		Original: pg.Original,
		SeasonNo: pg.seasonNo(),
		Year:     pg.Year,
		Plot:     pg.Plot,
		Genres:   append([]string{"Аниме"}, pg.Genres...),
		Poster:   pg.Poster,
		Finished: pg.finished(),
	}
}

// Search — поиск сайта. Выдача — ссылки на записи, за каждой нужна страница,
// поэтому их немного.
func (p *Provider) Search(ctx context.Context, query string, limit int) ([]dp.Title, error) {
	if limit <= 0 || limit > 6 {
		limit = 6
	}
	q := url.Values{"do": {"search"}, "subaction": {"search"}, "story": {query}}
	body, err := p.html(ctx, "/index.php?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var out []dp.Title
	for _, id := range idsIn(searchResults(body)) {
		if len(out) >= limit {
			break
		}
		t, err := p.Title(ctx, kernel.ProviderRef{ProviderID: ProviderID, ItemID: id})
		if err != nil {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

// searchResults — часть страницы с находками: в шапке и подвале ссылки на
// популярное, они в выдачу не входят.
func searchResults(page string) string {
	i := strings.Index(page, `id="dle-content"`)
	if i < 0 {
		return page
	}
	return page[i:]
}

// Episodes — серии из своего плеера. Длины серий сайт не знает.
func (p *Provider) Episodes(ctx context.Context, ref kernel.ProviderRef) ([]dp.Episode, error) {
	pg, err := p.page(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	if pg.Movie {
		return []dp.Episode{{Ref: ref, SeasonNo: 0, EpisodeNo: 1}}, nil
	}
	pl, err := p.player(ctx, pg)
	if err != nil {
		return nil, err
	}
	var out []dp.Episode
	for _, e := range pl.Episodes {
		if e.Number < 1 {
			continue
		}
		out = append(out, dp.Episode{Ref: ref, SeasonNo: 1, EpisodeNo: e.Number,
			Thumbnail: absOn(pl.Origin, e.Poster)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EpisodeNo < out[j].EpisodeNo })
	return out, nil
}

// absOn — адрес от корня плеера в полный.
func absOn(origin, s string) string {
	if s == "" || strings.HasPrefix(s, "http") {
		return s
	}
	return origin + "/" + strings.TrimLeft(s, "/")
}

// ChangedSince — записи с ленты главной; since нулевое — ещё и вся карта
// сайта (она отстаёт на месяц, поэтому одной её мало).
func (p *Provider) ChangedSince(ctx context.Context, since time.Time, fn func(dp.Title) error) error {
	var ids []string
	seen := map[string]bool{}
	add := func(list []string) {
		for _, id := range list {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	pages := freshPages
	if since.IsZero() {
		pages = maxFeedPages
	}
	for n := 1; n <= pages; n++ {
		path := "/"
		if n > 1 {
			path = "/page/" + strconv.Itoa(n) + "/"
		}
		body, err := p.html(ctx, path)
		if err != nil {
			if n > 1 && errors.Is(err, kernel.ErrNotFound) {
				break // лента кончилась
			}
			return err
		}
		before := len(ids)
		add(idsIn(feedItems(body)))
		if len(ids) == before {
			break
		}
	}
	if since.IsZero() {
		if body, err := p.html(ctx, "/sitemap.xml"); err == nil {
			add(idsIn(body))
		}
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		t, err := p.Title(ctx, kernel.ProviderRef{ProviderID: ProviderID, ItemID: id})
		if err != nil {
			continue // одна битая запись не рвёт обход
		}
		if err := fn(t); err != nil {
			return err
		}
	}
	return nil
}

// feedItems — список записей ленты без карусели популярного и подвала.
func feedItems(page string) string {
	i := strings.Index(page, `id="dle-content"`)
	if i < 0 {
		return page
	}
	return page[i:]
}

// Resolve — поток серии из своего плеера AniDub.
func (p *Provider) Resolve(ctx context.Context, req dp.ResolveRequest) (dp.Source, error) {
	pg, err := p.page(ctx, req.Ref.ItemID)
	if err != nil {
		return dp.Source{}, err
	}
	src, err := p.own(ctx, pg, req.Episode, req.Client.MaxHeight)
	if err != nil {
		return dp.Source{}, fmt.Errorf("anidub: %s e%d: %w", pg.ID, req.Episode, err)
	}
	src.Variants = []dp.Variant{{ID: variantID, Title: "AniDUB", Player: "AniDUB"}}
	src.Variant = variantID
	return src, nil
}

// Voices — озвучка у площадки одна, своя: есть серия в плеере — есть
// AniDUB. В общем списке она сходится с AniDUB у CVH и Kodik (ADR-0011).
func (p *Provider) Voices(ctx context.Context, ref kernel.ProviderRef, _, episode int) ([]dp.Voice, error) {
	pg, err := p.page(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	pl, err := p.player(ctx, pg)
	if err != nil {
		return nil, err
	}
	for _, e := range pl.Episodes {
		if (pg.Movie && len(pl.Episodes) == 1) || e.Number == episode {
			return []dp.Voice{{Title: "AniDUB", Variant: variantID, Player: "AniDUB"}}, nil
		}
	}
	return nil, fmt.Errorf("anidub: %s e%d: %w", pg.ID, episode, kernel.ErrNotFound)
}

// own — поток своего плеера. vid.php отдаёт мастер-плейлист с подписанными
// ссылками; шлюз берёт его сам, с заголовками плеера.
func (p *Provider) own(ctx context.Context, pg titlePage, episode, maxHeight int) (dp.Source, error) {
	pl, err := p.player(ctx, pg)
	if err != nil {
		return dp.Source{}, err
	}
	var link string
	for _, e := range pl.Episodes {
		if (pg.Movie && len(pl.Episodes) == 1) || e.Number == episode {
			link = e.Link
			break
		}
	}
	if link == "" {
		return dp.Source{}, fmt.Errorf("anidub: в плеере нет серии %d: %w", episode, kernel.ErrNotFound)
	}
	ttl := time.Duration(pl.TTLSec) * time.Second
	if ttl <= 0 {
		ttl = 2 * time.Hour
	}
	rends := []dp.Rendition{{Height: 720}, {Height: 480}}
	if maxHeight > 0 && maxHeight < 720 {
		rends = rends[1:]
	}
	return dp.Source{
		Protocol: "HLS",
		URL:      pl.Origin + "/vid.php?v=" + url.QueryEscape(link),
		Headers: map[string]string{
			"User-Agent": embeds.UserAgent,
			"Referer":    pl.Origin + "/",
			"Origin":     pl.Origin,
		},
		// Плейлист — у плеера, сегменты — на CDN.
		AllowedOrigins: []string{embeds.OriginOf(pl.Origin), "anivids.link"},
		// Подпись CDN живёт streamTtl; тикет обновится раньше.
		ExpiresAt:          time.Now().Add(ttl - 10*time.Minute),
		Passthrough:        true,
		DropOutsideOrigins: true,
		Renditions:         rends,
	}, nil
}
