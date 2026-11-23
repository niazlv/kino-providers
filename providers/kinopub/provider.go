// Package kinopub — провайдер площадки kino.pub.
//
// Единственное место в платформе, знающее про kino.pub. Всё, что выше,
// работает с канонической моделью и не подозревает, откуда пришли данные.
// Поэтому маппинг живёт здесь: каноническая модель принадлежит платформе,
// а не библиотеке источника.
//
// Сама работа с API вынесена в github.com/niazlv/kinopub-downloader/pkg/kinopub —
// ту же библиотеку использует CLI-загрузчик. Реализация одна: расхождение
// между «как качает утилита» и «как резолвит платформа» невозможно.
package kinopub

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	kp "github.com/niazlv/kinopub-downloader/pkg/kinopub"
	"github.com/niazlv/kinopub-downloader/pkg/kinopub/session"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

// ProviderID — идентификатор в реестре и в external_refs.
const ProviderID = "kinopub"

// allowedOrigins — куда провайдеру позволено уводить запросы.
//
// Замерено на живом API: мастер-плейлист отдаёт api.service-kp.com,
// а сегменты лежат на <uuid>.ams-static-NN.cdntogo.net, где меняется и
// номер сервера, и uuid контента. Поэтому здесь суффиксы доменов, а не
// конкретные хосты; сравнение на границе метки делает Upstream.OriginAllowed.
//
// С 13.11.2026 площадка (теперь Kino.Watch) отдаёт API и мастер-плейлисты
// с api.srvkp.com: без этого домена в списке шлюз отвечает 403 на любой её
// поток. Старые оставлены: площадка вращает домены.
var allowedOrigins = []string{"service-kp.com", "srvkp.com", "cdntogo.net"}

// Provider реализует app/provider.Provider.
type Provider struct {
	api *kp.Client
	// items — минутный кеш ответов по тайтлу, см. itemcache.go.
	items *itemCache
}

// New собирает провайдера поверх готового клиента API.
//
// HTTP-клиент приходит СНАРУЖИ и не создаётся здесь: API площадки
// блокируется, и вызывающий обязан иметь возможность задать VPN-выход
// или прокси (ADR-0003).
func New(api *kp.Client) *Provider { return &Provider{api: api, items: newItemCache()} }

// NewFromStoredSession поднимает провайдера из сохранённой сессии утилиты.
// Удобно для локального запуска и тестов: авторизация уже лежит на машине.
func NewFromStoredSession(ctx context.Context, httpClient *http.Client) (*Provider, error) {
	s, err := session.Load()
	if err != nil {
		return nil, fmt.Errorf("kinopub: сессия: %w", err)
	}
	if st := s.Status(); !st.Ready() {
		return nil, fmt.Errorf("kinopub: нет API-токена.\n%s", st.Hint())
	}
	api, err := s.Client(ctx, httpClient)
	if err != nil {
		return nil, fmt.Errorf("kinopub: клиент: %w", err)
	}
	return New(api), nil
}

func (p *Provider) Describe(ctx context.Context) (dp.Descriptor, error) {
	// Живость проверяем реальным запросом: провайдер, который «есть»,
	// но чей токен протух, хуже отсутствующего — он молча ломает синк.
	if _, err := p.api.User(ctx); err != nil {
		return dp.Descriptor{}, fmt.Errorf("kinopub: проверка токена: %w", err)
	}
	return dp.Descriptor{
		APIMajor:        dp.APIMajor,
		APIMinor:        0,
		ProviderID:      ProviderID,
		ProviderVersion: "0.1.0",
		Name:            "kinopub",
		Capabilities: []dp.Capability{
			dp.CapSearch, dp.CapSyncDelta, dp.CapMultiAudio,
			dp.CapSubtitles, dp.CapHLS, dp.CapProgressive, dp.CapVoices,
		},
	}, nil
}

func (p *Provider) Search(ctx context.Context, query string, limit int) ([]dp.Title, error) {
	if limit <= 0 {
		limit = 25
	}
	page, err := p.api.Search(ctx, query, kp.ItemsQuery{PerPage: limit})
	if err != nil {
		return nil, fmt.Errorf("kinopub: поиск %q: %w", query, err)
	}
	out := make([]dp.Title, 0, len(page.Items))
	for _, it := range page.Items {
		out = append(out, toTitle(it))
	}
	return out, nil
}

func (p *Provider) Title(ctx context.Context, ref kernel.ProviderRef) (dp.Title, error) {
	it, err := p.api.Item(ctx, ref.ItemID)
	if err != nil {
		return dp.Title{}, fmt.Errorf("kinopub: тайтл %s: %w", ref, err)
	}
	return toTitle(it), nil
}

func (p *Provider) Episodes(ctx context.Context, ref kernel.ProviderRef) ([]dp.Episode, error) {
	it, err := p.api.Item(ctx, ref.ItemID)
	if err != nil {
		return nil, fmt.Errorf("kinopub: эпизоды %s: %w", ref, err)
	}
	var out []dp.Episode
	for _, s := range it.Seasons {
		for _, v := range s.Episodes {
			out = append(out, dp.Episode{
				Ref:         ref,
				SeasonNo:    seasonOf(s.Number, v),
				EpisodeNo:   v.Number,
				Title:       v.Title,
				DurationSec: v.Duration,
				Thumbnail:   v.Thumbnail,
			})
		}
	}
	// Фильм — это тоже один «эпизод»: единая форма избавляет вышележащие
	// слои от ветвления «фильм или сериал» на каждом шаге.
	if len(out) == 0 && len(it.Videos) > 0 {
		v := it.Videos[0]
		out = append(out, dp.Episode{
			Ref: ref, SeasonNo: 0, EpisodeNo: 1,
			Title: v.Title, DurationSec: v.Duration, Thumbnail: v.Thumbnail,
		})
	}
	return out, nil
}

func (p *Provider) ChangedSince(ctx context.Context, since time.Time, fn func(dp.Title) error) error {
	return p.api.ChangedSince(ctx, since, kp.ItemsQuery{PerPage: 50}, func(it kp.Item) error {
		return fn(toTitle(it))
	})
}

// ── маппинг ────────────────────────────────────────────────────────────────

func toTitle(it kp.Item) dp.Title {
	genres := make([]string, 0, len(it.Genres))
	for _, g := range it.Genres {
		genres = append(genres, g.Title)
	}
	countries := make([]string, 0, len(it.Countries))
	for _, c := range it.Countries {
		countries = append(countries, c.Title)
	}
	return dp.Title{
		Ref:  kernel.ProviderRef{ProviderID: ProviderID, ItemID: strconv.Itoa(it.ID)},
		Kind: kindOf(it.Type),
		// Библиотека уже канонизирует imdb в "tt0898266"; здесь ничего
		// доводить не надо, и это намеренно — иначе форма расползётся
		// по двум местам.
		IMDB:       it.IMDBID(),
		Kinopoisk:  it.KinopoiskID(),
		Title:      it.Title,
		Year:       it.Year,
		Plot:       it.Plot,
		Genres:     genres,
		Countries:  countries,
		Poster:     it.Posters.PosterURL(),
		Finished:   it.Finished,
		UpdatedAt:  it.UpdatedTime(),
		CreatedAt:  unixOrZero(it.CreatedAt),
		Popularity: popularityOf(it),
	}
}

// popularityOf — сколько людей знают произведение, по двум нижним оценкам:
// сколько человек оценили его на Кинопоиске и сколько смотрели здесь.
// Берётся бо́льшая — каждая лишь недосчитывает.
//
// Просмотры kinopub считаются посерийно, поэтому делятся на число серий:
// без этого «Теория большого взрыва» (280 серий, 20 млн) заслоняла бы
// любой фильм. Серий в листинге нет, но их число видно из длительности:
// общая, делённая на среднюю. IMDb — только когда Кинопоиск не знает:
// его аудитория не наша, и западное получало бы вдвое-втрое больше
// русского.
func popularityOf(it kp.Item) int64 {
	votes := int64(it.KinopoiskVotes)
	if votes == 0 {
		votes = int64(it.IMDBVotes)
	}
	views := int64(it.Views)
	if avg := it.Duration.Average; avg > 0 && it.Duration.Total > avg {
		views = int64(float64(views) * avg / it.Duration.Total)
	}
	return max(votes, views)
}

// kindOf сводит типы площадки к двум каноническим.
// Незнакомый тип считаем сериалом: у него есть сезоны, и ошибка в эту
// сторону чинится сама, а обратная теряет серии.
func kindOf(t string) string {
	if strings.EqualFold(t, "movie") {
		return "movie"
	}
	return "series"
}

// seasonOf берёт номер сезона у самой серии, а не у контейнера: площадки
// расходятся, и SNumber точнее.
func seasonOf(seasonNumber int, v kp.Video) int {
	if v.SNumber > 0 {
		return v.SNumber
	}
	return seasonNumber
}

// NewFromToken собирает провайдера по явному токену.
//
// Нужен для контейнера: хранилище утилиты шифруется ключом машины, и внутри
// docker оно не расшифруется — там другой seed. Токен приезжает переменной
// окружения, а достать его из локального хранилища помогает `make kinopub-token`.
func NewFromToken(httpClient *http.Client, apiBase, token, userAgent string) *Provider {
	opts := []kp.Option{}
	if userAgent != "" {
		opts = append(opts, kp.WithUserAgent(userAgent))
	}
	return New(kp.New(httpClient, apiBase, token, opts...))
}

// unixOrZero: ноль у площадки значит «не сказано», а не «эпоха Unix».
func unixOrZero(sec int64) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}
