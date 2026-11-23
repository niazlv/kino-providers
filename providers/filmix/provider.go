// Package filmix — провайдер Filmix через API его приложений для ТВ и
// телефонов.
//
// Устройство, сверенное 2026-11-15 с российского адреса сервера:
//   - /api/v2/search?story=… — поиск по названию; номеров Кинопоиска и IMDb
//     у Filmix нет ни в поиске, ни в карточке;
//   - /api/v2/post/{id} — карточка с player_links: у фильма список файлов
//     по озвучкам («…_[2160,1440,1080,720,480,].mp4»), у сериала —
//     сезон → озвучка → серия → шаблон «…_%s.mp4» и список качеств;
//   - файлы — обычный MP4 (PROGRESSIVE), подпись в пути, к адресу не
//     привязана; HLS-вид того же файла гостю отвечает 403;
//   - без аккаунта (пустой user_dev_token) настоящие только 480p и 720p, на
//     1080p и выше — заглушка в 10 МБ. Токен устройства (filmix.my/consoles)
//     с подпиской PRO открывает 1080p, с PRO+ — 4K и HDR;
//   - домен API меняется (filmixapp.cyou, filmixapp.vip, fxapp.biz) —
//     поэтому он в настройке, а не в коде.
//
// Площадка — запасная: своих тайтлов в каталог она не заводит (без номеров
// склейка по названию путала бы одноимённые), а находится по названию и
// году для тайтла, который уже открыли (Lookup).
package filmix

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/niazleushkin/kino/internal/domain/catalog"
	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// ProviderID — идентификатор в реестре и в external_refs.
const ProviderID = "filmix"

// DefaultAPI — адрес API приложения на 2026-11-15.
const DefaultAPI = "http://filmixapp.cyou"

// guestMaxHeight — выше этого без подписки отдаётся заглушка.
const guestMaxHeight = 720

// appUA — User-Agent приложения. С браузерным API отдаёт карточку без
// файлов и без рейтингов («movie»: [], «kp_votes»: «-») — сверено
// 2026-11-15; файлы с CDN качаются с ним же.
const appUA = "okhttp/4.12.0"

// linkTTL — сколько верить адресу файла. Срока в адресе нет; карточка
// перечитывается на каждый резолв, так что это лишь верхняя граница тикета.
const linkTTL = 3 * time.Hour

type Provider struct {
	c     *embeds.Client
	api   string
	token string
	dev   string
	// maxHeight — потолок качества: без токена 720, с токеном — что даёт
	// подписка (её уровень API не называет; FILMIX_MAX_HEIGHT уточняет).
	maxHeight int

	posts *embeds.Cache[string, *post]
}

// New: api — адрес API (пусто — DefaultAPI), token — токен устройства
// (пусто — гость), maxHeight — потолок качества (0 — по токену).
func New(hc *http.Client, api, token string, maxHeight int) *Provider {
	if api == "" {
		api = DefaultAPI
	}
	if maxHeight <= 0 {
		maxHeight = guestMaxHeight
		if token != "" {
			maxHeight = 2160
		}
	}
	// Номер устройства постоянный: приложение шлёт свой при каждом
	// запросе, а токен выдаётся под номер.
	sum := sha256.Sum256([]byte("kino-filmix:" + token))
	c := embeds.NewClient(hc, 0)
	api = strings.TrimRight(api, "/")
	c.SetHostGap(hostOf(api), 250*time.Millisecond)
	return &Provider{
		c: c, api: api, token: token, dev: hex.EncodeToString(sum[:8]), maxHeight: maxHeight,
		posts: embeds.NewCache[string, *post](10*time.Minute, 500),
	}
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Hostname()
}

func (p *Provider) Describe(ctx context.Context) (dp.Descriptor, error) {
	// Живость — карточкой «Интерстеллара»: поиск дешевле, но он отвечает и
	// тогда, когда карточки (а с ними и файлы) не отдаются.
	pt, err := p.fetchPost(ctx, "81482")
	if err != nil {
		return dp.Descriptor{}, fmt.Errorf("filmix: API не отвечает: %w", err)
	}
	if len(pt.movie) == 0 {
		// Так API отвечает «не тому» клиенту: карточка есть, файлов нет.
		return dp.Descriptor{}, fmt.Errorf("filmix: карточка без файлов — API не признаёт клиента: %w", kernel.ErrUnavailable)
	}
	return dp.Descriptor{
		APIMajor:        dp.APIMajor,
		ProviderID:      ProviderID,
		ProviderVersion: "0.1.0",
		Name:            "Filmix",
		Capabilities: []dp.Capability{
			dp.CapLookup, dp.CapProgressive, dp.CapVariants, dp.CapVoices,
		},
	}, nil
}

// query — параметры, которые шлёт приложение: без них API отвечает пусто.
func (p *Provider) query(extra url.Values) string {
	q := url.Values{
		"app_lang": {"ru_RU"}, "user_dev_apk": {"2.2.13"}, "user_dev_id": {p.dev},
		"user_dev_name": {"Xiaomi 24069PC21G"}, "user_dev_os": {"12"},
		"user_dev_token": {p.token}, "user_dev_vendor": {"Xiaomi"},
	}
	for k, v := range extra {
		q[k] = v
	}
	return q.Encode()
}

func (p *Provider) get(ctx context.Context, path string, extra url.Values) ([]byte, error) {
	resp, err := p.c.Get(ctx, p.api+path+"?"+p.query(extra), map[string]string{
		"Accept": "application/json", "User-Agent": appUA,
	})
	if err != nil {
		return nil, err
	}
	if resp.Status != 200 {
		return nil, statusKind("filmix: "+path, resp.Status)
	}
	return resp.Body, nil
}

func statusKind(what string, status int) error {
	switch status {
	case http.StatusNotFound, http.StatusGone:
		return fmt.Errorf("%s: HTTP %d: %w", what, status, kernel.ErrNotFound)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%s: HTTP %d: %w", what, status, kernel.ErrBusy)
	}
	return fmt.Errorf("%s: HTTP %d: %w", what, status, kernel.ErrUnavailable)
}

// fetchPost — карточка без кеша: адреса файлов в ней подписаны.
func (p *Provider) fetchPost(ctx context.Context, id string) (*post, error) {
	body, err := p.get(ctx, "/api/v2/post/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	pt, err := parsePost(body)
	if err != nil {
		return nil, err
	}
	p.posts.Put(id, pt)
	return pt, nil
}

// post — карточка из кеша: для метаданных и списка серий свежесть адресов
// не важна.
func (p *Provider) post(ctx context.Context, id string) (*post, error) {
	if pt, ok := p.posts.Get(id); ok {
		return pt, nil
	}
	return p.fetchPost(ctx, id)
}

func (p *Provider) Title(ctx context.Context, ref kernel.ProviderRef) (dp.Title, error) {
	pt, err := p.post(ctx, ref.ItemID)
	if err != nil {
		return dp.Title{}, err
	}
	return toTitle(pt), nil
}

func toTitle(pt *post) dp.Title {
	kind := "movie"
	if pt.Serial() {
		kind = "series"
	}
	title := pt.Title
	if pt.Original != "" && !strings.EqualFold(pt.Original, pt.Title) {
		title = pt.Title + " / " + pt.Original
	}
	if title == "" {
		title = pt.Original
	}
	return dp.Title{
		Ref:      kernel.ProviderRef{ProviderID: ProviderID, ItemID: strconv.Itoa(pt.ID)},
		Kind:     kind,
		Title:    title,
		Original: pt.Original,
		Year:     pt.Year,
		Plot:     strings.TrimSpace(pt.Story),
		Poster:   pt.Poster,
		// Жанры не отдаём: у Filmix они во множественном числе
		// («Драмы»), и заполнить ими пустые жанры тайтла значило бы
		// завести второй словарь жанров.
	}
}

// Search не поддерживается (нет CapSearch): находки без номеров
// заводили бы в каталог двойники.
func (p *Provider) Search(context.Context, string, int) ([]dp.Title, error) { return nil, nil }

// ChangedSince не поддерживается (нет CapSyncDelta): каталог Filmix не
// обходится, площадка находится для уже открытых тайтлов.
func (p *Provider) ChangedSince(context.Context, time.Time, func(dp.Title) error) error { return nil }

// Lookup — произведение по названию и году тайтла, который открыли.
//
// Номеров у Filmix нет, поэтому находка засчитывается, только если
// название (русское или оригинальное) совпало целиком, год тот же и вид
// тот же. Тогда ей приписываются номера тайтла — и склейка привязывает её
// именно к нему. Несколько подходящих — это почти всегда двойники у самого
// Filmix («Игра престолов» 2011 лежит дважды), а не разные произведения:
// берётся та, где больше файлов.
func (p *Provider) Lookup(ctx context.Context, ids dp.ExternalIDs) (dp.Title, error) {
	if ids.Empty() || ids.Year == 0 || (ids.Title == "" && ids.Original == "") {
		return dp.Title{}, fmt.Errorf("filmix: искать нечем: %w", kernel.ErrNotFound)
	}
	ru, _, _ := strings.Cut(ids.Title, " / ")
	keys := map[string]bool{}
	for _, n := range []string{ru, ids.Original} {
		if k := catalog.NormalizeName(n); k != "" {
			keys[k] = true
		}
	}
	var queries []string
	for _, q := range []string{ids.Original, ru} {
		if q = strings.TrimSpace(q); q != "" && !contains(queries, q) {
			queries = append(queries, q)
		}
	}
	cands := map[int]bool{}
	var lastErr error
	for _, q := range queries {
		hits, err := p.search(ctx, q)
		if err != nil {
			lastErr = err
			continue
		}
		for _, h := range hits {
			if h.Year == ids.Year && (keys[catalog.NormalizeName(h.Title)] || keys[catalog.NormalizeName(h.Original)]) {
				cands[h.ID] = true
			}
		}
		if len(cands) > 0 {
			break
		}
	}
	var found []*post
	for id := range cands {
		pt, err := p.post(ctx, strconv.Itoa(id))
		if err != nil {
			lastErr = err
			continue
		}
		if ids.Kind != "" && (ids.Kind == "series") != pt.Serial() {
			continue
		}
		if len(pt.movie) == 0 && len(pt.series) == 0 {
			// Карточка без файлов: смотреть с неё нечего.
			continue
		}
		found = append(found, pt)
	}
	if len(found) > 0 {
		best := found[0]
		for _, pt := range found[1:] {
			if pt.files() > best.files() || pt.files() == best.files() && pt.ID < best.ID {
				best = pt
			}
		}
		t := toTitle(best)
		t.IMDB, t.Kinopoisk = ids.IMDB, ids.Kinopoisk
		return t, nil
	}
	if lastErr != nil && len(cands) == 0 {
		return dp.Title{}, lastErr
	}
	return dp.Title{}, fmt.Errorf("filmix: %q %d не найден: %w", ru, ids.Year, kernel.ErrNotFound)
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

func (p *Provider) search(ctx context.Context, q string) ([]hit, error) {
	body, err := p.get(ctx, "/api/v2/search", url.Values{"story": {q}})
	if err != nil {
		return nil, err
	}
	return parseHits(body)
}

// Episodes — серии всех озвучек. Длительность у Filmix одна на сериал —
// оценка.
func (p *Provider) Episodes(ctx context.Context, ref kernel.ProviderRef) ([]dp.Episode, error) {
	pt, err := p.post(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	var out []dp.Episode
	for _, s := range sortedKeys(pt.series) {
		for _, e := range sortedKeys(pt.series[s]) {
			out = append(out, dp.Episode{
				Ref: ref, SeasonNo: s, EpisodeNo: e,
				DurationSec: pt.Duration * 60, DurationApprox: pt.Duration > 0,
			})
		}
	}
	return out, nil
}
