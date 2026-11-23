package anidub_test

// Живая проверка против настоящего сайта. Выключена по умолчанию:
//
//	KINO_LIVE=1 go test ./providers/anidub/ -v
//
// Подписанные адреса в вывод не идут — только хосты.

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
	prov "github.com/niazleushkin/kino/providers/anidub"
)

func TestLive_SearchEpisodesResolve(t *testing.T) {
	if os.Getenv("KINO_LIVE") == "" {
		t.Skip("живые тесты выключены; включить: KINO_LIVE=1")
	}
	hc := browserhttp.NewBrowserClient(nil)
	hc.Timeout = 60 * time.Second
	p := prov.New(hc, os.Getenv("ANIDUB_SITE"))
	ctx := context.Background()

	if _, err := p.Describe(ctx); err != nil {
		t.Fatalf("describe: %v", err)
	}
	found, err := p.Search(ctx, "Фрирен", 3)
	if err != nil || len(found) == 0 {
		t.Fatalf("поиск: %d %v", len(found), err)
	}
	for _, ti := range found {
		t.Logf("тайтл %s: %q сезон=%d год=%d вид=%s", ti.Ref.ItemID, ti.Title, ti.SeasonNo, ti.Year, ti.Kind)
	}
	ti := found[0]
	eps, err := p.Episodes(ctx, ti.Ref)
	if err != nil || len(eps) == 0 {
		t.Fatalf("серии: %d %v", len(eps), err)
	}
	t.Logf("серий %d, кадр первой: %v", len(eps), eps[0].Thumbnail != "")

	src, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ti.Ref, Season: 1, Episode: eps[0].EpisodeNo})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	u, _ := url.Parse(src.URL)
	t.Logf("вариант %s: %s хост=%s origins=%v", src.Variant, src.Protocol, u.Host, src.AllowedOrigins)
	// Мастер и плейлист качества — с заголовками тикета, как их тянет шлюз.
	master := get(t, hc, src.URL, src.Headers)
	var media string
	for _, line := range strings.Split(master, "\n") {
		if strings.HasPrefix(line, "http") {
			media = strings.TrimSpace(line)
			break
		}
	}
	if media == "" {
		t.Fatalf("в мастере нет качеств: %.120q", master)
	}
	mu, _ := url.Parse(media)
	pl := get(t, hc, media, src.Headers)
	t.Logf("качество: хост=%s сегментов=%d", mu.Host, strings.Count(pl, "#EXTINF"))
}

func get(t *testing.T, hc *http.Client, u string, hdr map[string]string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(string(body), "#EXTM3U") {
		t.Fatalf("HTTP %d: %.80q", resp.StatusCode, body)
	}
	return string(body)
}
