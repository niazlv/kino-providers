// Package jutsu — площадки семейства «Джутсу»: клоны jut.su на разных
// движках, у каждой свой каталог и свои плееры.
//
// Сам jut.su (и его официальное зеркало jutsuNNN.ru) с 16.08.2025 пускает к
// сериям только с платной подпиской Jutsu+, поэтому здесь его нет: без
// подписки площадка не отдаёт ни одного потока. Подключены клоны, где видео
// открыто (сверено 2026-10-03, сравнение — providers/docs/jutsu.md):
//
//   - jut-su.net и jutsu.tv — один движок (xfp): плееры отдаёт
//     /engine/ajax/controller.php по слотам — CVH по номеру MAL (до 1080p)
//     и Kodik. Плееры видны ТОЛЬКО российскому адресу: из-за границы в
//     слотах трейлеры с YouTube. Площадкам нужен прямой маршрут.
//   - jutsu-anime.ru — WordPress-каталог (j10) на базе Shikimori: франшиза
//     со всеми сезонами и фильмами, у каждого сезона свой номер MAL; плееры
//     на каждую серию отдельным запросом — Alloha (тот же балансер, что у
//     ЛордФильма: до 4K, внешние субтитры) и Kodik. Хостинг Beget отвечает
//     заглушкой «поставь cookie и обнови страницу» на частые запросы; мы её
//     не обходим, а пережидаем.
//   - jutsu-anime.org — DataLife Engine с вёрсткой jut.su: только Kodik,
//     внешних номеров нет, склейка — по названиям.
//
// jutsu-anime.ru с 01.11.2026 на «обслуживании»: каталог и плееры сняты,
// площадку стоит держать выключенной (PROVIDERS); код оставлен на случай
// возвращения.
// Взамен подключена YummyAnime (yummy.go): не клон jut.su, но плееры у неё
// те же — CVH по MAL, Kodik и Alloha, — и резолв общий.
//
// Видео ни одна из площадок не хранит, поток добывается у плееров (пакет
// embeds). Рекламы внутри потоков у этих плееров нет — только в их
// веб-обёртках, которые мы не используем.
package jutsu

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// Идентификаторы площадок в реестре и в external_refs.
const (
	NetID = "jutsu_net" // jut-su.net
	TVID  = "jutsu_tv"  // jutsu.tv
	RuID  = "jutsu_ru"  // jutsu-anime.ru
	OrgID = "jutsu_org" // jutsu-anime.org

	// YummyID — YummyAnime (yummyani.me, API api.yani.tv). В семейство
	// (IDs) не входит: живёт здесь ради общих плееров.
	YummyID = "yummy"
)

// IDs — все площадки семейства.
var IDs = []string{NetID, TVID, RuID, OrgID}

// engine — то, чем площадки семейства отличаются: где лежат страницы, как
// они размечены и откуда берутся плееры. Резолв, серии и склейка — общие.
type engine interface {
	// page — страница тайтла по номеру площадки.
	page(ctx context.Context, id string) (titlePage, error)
	// walk обходит тайтлы: все (full) или те, где что-то вышло.
	walk(ctx context.Context, full bool, fn func(titlePage) error) error
	// search — тайтлы по запросу, лучшие первыми, не больше limit.
	search(ctx context.Context, query string, limit int) ([]titlePage, error)
	// players — плееры серии. У j10 они свои у каждой серии, у остальных —
	// одни на страницу.
	players(ctx context.Context, pg titlePage, episode int) (players, error)
}

// titlePage — тайтл площадки, разобранный из её страницы.
type titlePage struct {
	ID        string // номер у площадки: ItemID в external_refs
	URL       string
	Title     string // без маркера сезона
	Season    int    // из заголовка; 0 — не сказано
	Original  string
	AltTitles []string
	Movie     bool
	Aired     int // вышло серий, если площадка говорит
	Finished  bool
	Genres    []string
	Year      int
	Poster    string
	Plot      string
	Minutes   int    // длительность серии, оценка на весь тайтл
	MAL       string // номер MyAnimeList (он же у Shikimori)
	// KP — номер Кинопоиска, если площадка его знает. У аниме он один на
	// франшизу, а не на сезон, поэтому в тайтл идёт только у фильма.
	KP string
	// IMDB, Countries, Popularity — у площадок, описанных снаружи (NewSite):
	// у общих каталогов (не аниме) они и есть ключи склейки.
	IMDB       string
	Countries  []string
	Popularity int64

	// EpisodeNums — номера серий, если площадка перечисляет их сама (j10,
	// YummyAnime).
	EpisodeNums []int
	// EpisodeSecs — точная длина серий по номеру, если площадка её знает
	// (YummyAnime); без неё у серий одна оценка Minutes на весь тайтл.
	EpisodeSecs map[int]int

	// Плееры, известные со страницы.
	CVHPub string
	Kodik  string
	// geoHidden — вместо плееров площадка показала трейлеры: так xfp
	// отвечает зарубежному адресу.
	geoHidden bool
}

// players — плееры серии.
type players struct {
	MAL, CVHPub string // CDNVideoHub по номеру MAL
	Kodik       string // iframe Kodik: сериала, фильма или одной серии
	Alloha      string // iframe балансера Alloha для этой серии
	// Referer — страница площадки, под которую выданы подписи плееров.
	Referer string
}

func (p players) empty() bool { return p.MAL == "" && p.Kodik == "" && p.Alloha == "" }

// Provider — площадка семейства. Один тип на все: различия в engine.
type Provider struct {
	id, name, home string
	// health — адрес проверки живости; пусто — главная home.
	health string
	eng    engine
	// caps — возможности площадки, описанной снаружи (NewSite); nil —
	// по id, как у площадок семейства.
	caps []dp.Capability
	// general — каталог не аниме: жанр «Аниме» тайтлам не приписывается.
	general bool
	// version — версия описания площадки (у скрипта — его version).
	version string

	c      *embeds.Client
	kodik  *embeds.Kodik
	cvh    *embeds.CVH
	alloha *embeds.Alloha

	playlists *embeds.Cache[string, embeds.CVHPlaylist]
	kodikPg   *embeds.Cache[string, embeds.KodikPage]
	kodikErr  *embeds.Cache[string, error]
}

func newProvider(id, name, home string, c *embeds.Client) *Provider {
	return &Provider{
		id: id, name: name, home: home, c: c,
		kodik: embeds.NewKodik(c), cvh: embeds.NewCVH(c), alloha: embeds.NewAlloha(c, "", ""),
		playlists: embeds.NewCache[string, embeds.CVHPlaylist](10*time.Minute, 500),
		kodikPg:   embeds.NewCache[string, embeds.KodikPage](10*time.Minute, 500),
		kodikErr:  embeds.NewCache[string, error](10*time.Minute, 500),
	}
}

// New собирает площадку по идентификатору. hc приходит снаружи — маршрут
// наружу выбирает композиционный корень.
func New(id string, hc *http.Client) (*Provider, error) {
	switch id {
	case NetID:
		return newXFP(NetID, "Jut-su.net", "https://jut-su.net", hc), nil
	case TVID:
		return newXFP(TVID, "Jutsu TV", "https://jutsu.tv", hc), nil
	case RuID:
		return newJ10(hc), nil
	case OrgID:
		return newDLE(hc), nil
	case YummyID:
		return newYummy(hc, ""), nil
	}
	return nil, fmt.Errorf("jutsu: площадка %q неизвестна: %w", id, kernel.ErrInvalidInput)
}

func (p *Provider) Describe(ctx context.Context) (dp.Descriptor, error) {
	// Живость — реальным запросом: площадка, которая «есть», но не
	// отвечает, хуже отсутствующей.
	health := p.home + "/"
	if p.health != "" {
		health = p.health
	}
	resp, err := p.c.Get(ctx, health, map[string]string{"Accept": "text/html, application/json"})
	if err != nil {
		return dp.Descriptor{}, err
	}
	if resp.Status != 200 {
		return dp.Descriptor{}, fmt.Errorf("%s: проверка живости HTTP %d: %w", p.name, resp.Status, kernel.ErrUnavailable)
	}
	// Kodik есть у всех площадок семейства, а с ним и разметка пропуска
	// отдельным запросом.
	caps := []dp.Capability{dp.CapSearch, dp.CapSyncDelta, dp.CapHLS, dp.CapVariants, dp.CapVoices, dp.CapSegments}
	if p.caps != nil {
		caps = p.caps
	} else if p.id == NetID || p.id == TVID || p.id == YummyID {
		// Кадры серий — у CVH, а он есть у xfp и YummyAnime.
		caps = append(caps, dp.CapThumbnails)
	}
	if p.caps == nil && (p.id == RuID || p.id == YummyID) {
		// Внешние субтитры — у Alloha.
		caps = append(caps, dp.CapSubtitles)
	}
	return dp.Descriptor{
		APIMajor:        dp.APIMajor,
		ProviderID:      p.id,
		ProviderVersion: p.versionOr("0.1.0"),
		Name:            p.name,
		Capabilities:    caps,
	}, nil
}

func (p *Provider) Title(ctx context.Context, ref kernel.ProviderRef) (dp.Title, error) {
	pg, err := p.eng.page(ctx, ref.ItemID)
	if err != nil {
		return dp.Title{}, err
	}
	return p.toTitle(pg), nil
}

func (p *Provider) toTitle(pg titlePage) dp.Title {
	kind := "series"
	season := pg.Season
	if pg.Movie {
		kind, season = "movie", 0
	} else if season == 0 {
		// Площадки заводят страницу на сезон, и «без номера» у них значит
		// «единственный или первый».
		season = 1
	}
	// Кинопоиск склейка проверяет раньше MAL и кладёт элемент в сезон по
	// его названию. Номер Кинопоиска у сезонов аниме общий на франшизу:
	// с ним «Осень и зима» и «Весна и лето» A3! легли бы одним сезоном, а
	// сезон, верно привязанный по MAL, — в угаданный по имени. У фильма
	// номер свой, и склейка с kinopub по нему точна.
	kp := ""
	if pg.Movie || p.general {
		// У общего каталога номер Кинопоиска свой у каждого произведения.
		kp = pg.KP
	}
	title := pg.Title
	if pg.Original != "" && !strings.EqualFold(pg.Original, pg.Title) {
		// Та же форма, что у kinopub: «Русское / Original». Витрина и поиск
		// по каталогу видят оба названия.
		title = pg.Title + " / " + pg.Original
	}
	return dp.Title{
		Ref:       kernel.ProviderRef{ProviderID: p.id, ItemID: pg.ID},
		Kind:      kind,
		MAL:       pg.MAL,
		Kinopoisk: kp,
		IMDB:      pg.IMDB,
		Title:     title,
		Original:  pg.Original,
		AltTitles: pg.AltTitles,
		SeasonNo:  season,
		Year:      pg.Year,
		Plot:      pg.Plot,
		// Аниме — жанр, а не вид: так у kinopub, и так склейка отличает
		// аниме от одноимённого игрового кино.
		Genres:     p.genres(pg.Genres),
		Poster:     pg.Poster,
		Finished:   pg.Finished,
		Countries:  pg.Countries,
		Popularity: pg.Popularity,
	}
}

func (p *Provider) genres(g []string) []string {
	if p.general {
		return g
	}
	return append([]string{"Аниме"}, g...)
}

func (p *Provider) versionOr(def string) string {
	if p.version != "" {
		return p.version
	}
	return def
}

func (p *Provider) Search(ctx context.Context, query string, limit int) ([]dp.Title, error) {
	if limit <= 0 || limit > 8 {
		// За каждым результатом приходится открывать страницу: больше
		// восьми за один живой поиск — уже обход, а не поиск.
		limit = 8
	}
	pages, err := p.eng.search(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]dp.Title, 0, len(pages))
	for _, pg := range pages {
		out = append(out, p.toTitle(pg))
	}
	return out, nil
}

// ChangedSince обходит тайтлы. Дат у страниц нет, поэтому «с момента since»
// значит: полный обход по карте сайта, если since нулевое, иначе — только
// тайтлы из свежих списков, у которых сменилась отметка последней серии.
func (p *Provider) ChangedSince(ctx context.Context, since time.Time, fn func(dp.Title) error) error {
	return p.eng.walk(ctx, since.IsZero(), func(pg titlePage) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return fn(p.toTitle(pg))
	})
}

// listed — тайтл в списке площадки: номер и отметка последней серии. По
// отметке обход понимает, у кого появилась новая серия, не открывая
// страницу.
type listed struct {
	ID     string
	Marker string
}

// markers — последняя виденная отметка серии у тайтла в свежих списках.
// В памяти: после перезапуска один лишний проход по спискам ничего не
// стоит.
type markers struct {
	mu   sync.Mutex
	seen map[string]string
}

// changed — тайтлы, у которых сменилась отметка, без повторов.
func (m *markers) changed(items []listed) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen == nil {
		m.seen = map[string]string{}
	}
	var out []string
	dup := map[string]bool{}
	for _, it := range items {
		if it.ID == "" || dup[it.ID] {
			continue
		}
		dup[it.ID] = true
		if prev, ok := m.seen[it.ID]; ok && prev == it.Marker {
			continue
		}
		m.seen[it.ID] = it.Marker
		out = append(out, it.ID)
	}
	return out
}

// pagesOf открывает страницы по номерам, не больше limit; битые
// пропускаются.
func pagesOf(ctx context.Context, ids []string, limit int, page func(context.Context, string) (titlePage, error)) []titlePage {
	var out []titlePage
	for _, id := range ids {
		if len(out) >= limit || ctx.Err() != nil {
			break
		}
		if pg, err := page(ctx, id); err == nil {
			out = append(out, pg)
		}
	}
	return out
}

// walkIDs открывает страницы по номерам и отдаёт разобранные. Одна битая
// страница не рвёт весь обход.
func walkIDs(ctx context.Context, ids []string, page func(context.Context, string) (titlePage, error), fn func(titlePage) error) error {
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if err := ctx.Err(); err != nil {
			return err
		}
		pg, err := page(ctx, id)
		if err != nil {
			continue
		}
		if err := fn(pg); err != nil {
			return err
		}
	}
	return nil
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
