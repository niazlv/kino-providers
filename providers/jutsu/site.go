package jutsu

import (
	"context"
	"net/http"
	"time"

	"github.com/niazleushkin/kino/internal/adapter/providers/sitekit"

	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// Site, SitePage, SitePlayers, SiteOptions — описание площадки на чужих
// плеерах; живут в ядре (sitekit), потому что их заполняет хост скриптов.
type (
	Site        = sitekit.Site
	SitePage    = sitekit.SitePage
	SitePlayers = sitekit.SitePlayers
	SiteOptions = sitekit.SiteOptions
)

// NewSite собирает площадку из описания. hc — клиент её маршрута.
func NewSite(hc *http.Client, o SiteOptions, s Site) *Provider {
	gap := o.Gap
	if gap == 0 {
		gap = 300 * time.Millisecond
	}
	c := embeds.NewClient(hc, gap)
	p := newProvider(o.ID, o.Name, o.Home, c)
	p.health, p.general, p.version = o.Health, o.General, o.Version
	p.caps = []dp.Capability{dp.CapSearch, dp.CapSyncDelta, dp.CapHLS, dp.CapVariants, dp.CapVoices, dp.CapSegments}
	if o.Thumbs {
		p.caps = append(p.caps, dp.CapThumbnails)
	}
	if o.Subtitles {
		p.caps = append(p.caps, dp.CapSubtitles)
	}
	p.eng = siteEngine{s}
	return p
}

// siteEngine — Site под внутренний engine семейства.
type siteEngine struct{ s Site }

func (e siteEngine) page(ctx context.Context, id string) (titlePage, error) {
	sp, err := e.s.Page(ctx, id)
	if err != nil {
		return titlePage{}, err
	}
	return fromSite(sp), nil
}

func (e siteEngine) walk(ctx context.Context, full bool, fn func(titlePage) error) error {
	return e.s.Walk(ctx, full, func(sp SitePage) error { return fn(fromSite(sp)) })
}

func (e siteEngine) search(ctx context.Context, query string, limit int) ([]titlePage, error) {
	pages, err := e.s.Search(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]titlePage, 0, len(pages))
	for _, sp := range pages {
		out = append(out, fromSite(sp))
	}
	return out, nil
}

func (e siteEngine) players(ctx context.Context, pg titlePage, episode int) (players, error) {
	sp, err := e.s.Players(ctx, toSite(pg), episode)
	if err != nil {
		return players{}, err
	}
	mal := sp.MAL
	if mal == "" && sp.CVHPub != "" {
		mal = pg.MAL
	}
	ref := sp.Referer
	if ref == "" {
		ref = pg.URL
	}
	return players{MAL: mal, CVHPub: sp.CVHPub, Kodik: sp.Kodik, Alloha: sp.Alloha, Referer: ref}, nil
}

func fromSite(sp SitePage) titlePage {
	return titlePage{
		ID: sp.ID, URL: sp.URL, Title: sp.Title, Season: sp.Season, Original: sp.Original,
		AltTitles: sp.AltTitles, Movie: sp.Movie, Aired: sp.Aired, Finished: sp.Finished,
		Genres: sp.Genres, Year: sp.Year, Poster: sp.Poster, Plot: sp.Plot, Minutes: sp.Minutes,
		MAL: sp.MAL, KP: sp.KP, IMDB: sp.IMDB, Countries: sp.Countries, Popularity: sp.Popularity,
		EpisodeNums: sp.EpisodeNums, EpisodeSecs: sp.EpisodeSecs,
	}
}

func toSite(pg titlePage) SitePage {
	return SitePage{
		ID: pg.ID, URL: pg.URL, Title: pg.Title, Season: pg.Season, Original: pg.Original,
		AltTitles: pg.AltTitles, Movie: pg.Movie, Aired: pg.Aired, Finished: pg.Finished,
		Genres: pg.Genres, Year: pg.Year, Poster: pg.Poster, Plot: pg.Plot, Minutes: pg.Minutes,
		MAL: pg.MAL, KP: pg.KP, IMDB: pg.IMDB, Countries: pg.Countries, Popularity: pg.Popularity,
		EpisodeNums: pg.EpisodeNums, EpisodeSecs: pg.EpisodeSecs,
	}
}
