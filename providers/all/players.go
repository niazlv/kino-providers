package all

import (
	"context"
	"net/http"

	"github.com/niazleushkin/kino/internal/adapter/providers/script"
	"github.com/niazleushkin/kino/internal/adapter/providers/sitekit"
	"github.com/niazleushkin/kino/providers/embeds"
	"github.com/niazleushkin/kino/providers/jutsu"
)

// players — разбор чужих плееров для хоста скриптов (script.Players): путь
// «чужие плееры» идёт через общий код семейства «Джутсу», Sibnet и AniBoom —
// через embeds. Хост скриптов сам этого кода не знает (ADR-0018).
type players struct{}

func init() { script.SetPlayers(players{}) }

func (players) NewSite(hc *http.Client, o sitekit.SiteOptions, s sitekit.Site) script.SiteProvider {
	return jutsu.NewSite(hc, o, s)
}

func (players) Sibnet(ctx context.Context, c *sitekit.Client, shellURL, referer string) (sitekit.Stream, error) {
	return embeds.Sibnet(ctx, c, shellURL, referer)
}

func (players) AniBoom(ctx context.Context, c *sitekit.Client, embedURL, referer string) (sitekit.Stream, error) {
	st, _, err := embeds.AniBoom(ctx, c, embedURL, referer)
	return st, err
}
