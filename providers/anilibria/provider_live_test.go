package anilibria_test

// Живая проверка против настоящего API. Выключена по умолчанию:
//
//	KINO_LIVE=1 go test ./providers/anilibria/ -v
//
// Подписанных адресов у Анилибрии нет, но в вывод идут только хосты.

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/niazlv/kinopub-downloader/pkg/browserhttp"

	dp "github.com/niazleushkin/kino/internal/domain/provider"
	prov "github.com/niazleushkin/kino/providers/anilibria"
)

func TestLive_SearchEpisodesResolve(t *testing.T) {
	if os.Getenv("KINO_LIVE") == "" {
		t.Skip("живые тесты выключены; включить: KINO_LIVE=1")
	}
	hc := browserhttp.NewBrowserClient(nil)
	hc.Timeout = 60 * time.Second
	p := prov.New(hc, os.Getenv("ANILIBRIA_API"))
	ctx := context.Background()

	d, err := p.Describe(ctx)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	t.Logf("%s (%s) умеет %v", d.Name, d.ProviderID, d.Capabilities)

	found, err := p.Search(ctx, "Фрирен", 5)
	if err != nil || len(found) == 0 {
		t.Fatalf("поиск: %d %v", len(found), err)
	}
	ti := found[0]
	t.Logf("тайтл: %q mal=%s сезон=%d вид=%s", ti.Title, ti.MAL, ti.SeasonNo, ti.Kind)

	eps, err := p.Episodes(ctx, ti.Ref)
	if err != nil || len(eps) == 0 {
		t.Fatalf("серии: %d %v", len(eps), err)
	}
	src, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ti.Ref, Season: 1, Episode: 2,
		Client: dp.ClientProfile{MaxHeight: 720, SupportsHLS: true}})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	u, _ := url.Parse(src.URL)
	t.Logf("поток: %s хост=%s origins=%v разметка=%+v", src.Protocol, u.Host, src.AllowedOrigins, src.Segments)

	resp, err := hc.Get(src.URL)
	if err != nil {
		t.Fatalf("плейлист: %v", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(string(body), "#EXTM3U") {
		t.Fatalf("плейлист HTTP %d: %.80q", resp.StatusCode, body)
	}
	// Реклама в плейлисте была бы сегментами с чужого хоста.
	for _, line := range strings.Split(string(body), "\n") {
		if strings.HasPrefix(line, "http") && !strings.Contains(line, src.AllowedOrigins[0]) {
			t.Errorf("сегмент с чужого хоста: %.60s", line)
		}
	}

	n := 0
	since := time.Now().Add(-48 * time.Hour)
	if err := p.ChangedSince(ctx, since, func(dp.Title) error { n++; return nil }); err != nil {
		t.Fatalf("обход: %v", err)
	}
	t.Logf("обновлено за двое суток: %d", n)
}
