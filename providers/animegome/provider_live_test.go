package animegome_test

// Живая проверка против настоящей площадки. Выключена по умолчанию:
//
//	KINO_LIVE=1 go test ./providers/animegome/ -v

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

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	prov "github.com/niazleushkin/kino/providers/animegome"
)

func TestLive_TitleEpisodesResolve(t *testing.T) {
	if os.Getenv("KINO_LIVE") == "" {
		t.Skip("живые тесты выключены; включить: KINO_LIVE=1")
	}
	var proxy *url.URL
	if s := os.Getenv("KINO_PROXY"); s != "" {
		proxy, _ = url.Parse(s)
	}
	hc := browserhttp.NewBrowserClient(proxy)
	hc.Timeout = 60 * time.Second
	p := prov.New(hc)
	ctx := context.Background()

	if _, err := p.Describe(ctx); err != nil {
		t.Fatalf("describe: %v", err)
	}
	// «Принцесса-шпионка»: у kinopub она есть — эта площадка её дополняет.
	ref := kernel.ProviderRef{ProviderID: prov.ProviderID, ItemID: "princessa-shpionka-421"}
	ti, err := p.Title(ctx, ref)
	if err != nil {
		t.Fatalf("title: %v", err)
	}
	t.Logf("тайтл: %q год=%d сезон=%d mal=%s вид=%s", ti.Title, ti.Year, ti.SeasonNo, ti.MAL, ti.Kind)
	if ti.MAL != "35240" || ti.Year != 2017 {
		t.Fatalf("метаданные: %+v", ti)
	}
	eps, err := p.Episodes(ctx, ref)
	if err != nil || len(eps) != 12 {
		t.Fatalf("серии: %d %v", len(eps), err)
	}
	if !eps[0].DurationApprox {
		t.Fatal("длительность со страницы выдана за точную длину серии")
	}

	src, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 10,
		VariantLabel: "AniLibria", Client: dp.ClientProfile{MaxHeight: 1080, SupportsHLS: true}})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	u, _ := url.Parse(src.URL)
	t.Logf("поток: %s хост=%s вариант=%s из %d", src.Protocol, u.Host, src.Variant, len(src.Variants))
	for _, v := range src.Variants {
		t.Logf("  вариант %-6s %s (%s)", v.ID, v.Title, v.Player)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	for k, v := range src.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Range", "bytes=0-2047")
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("поток: %v", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	resp.Body.Close()
	if resp.StatusCode/100 != 2 || (src.Protocol == "HLS" && !strings.HasPrefix(string(body), "#EXTM3U")) {
		t.Fatalf("поток HTTP %d: %.60q", resp.StatusCode, body)
	}

	// Каждый плеер по разу — чтобы поломка одного была видна сразу.
	tried := map[string]bool{}
	for _, v := range src.Variants {
		if tried[v.Player] {
			continue
		}
		tried[v.Player] = true
		alt, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 10, Variant: v.ID,
			Client: dp.ClientProfile{MaxHeight: 1080, SupportsHLS: true}})
		if err != nil {
			t.Logf("плеер %s (%s): %v", v.Player, v.ID, err)
			continue
		}
		au, _ := url.Parse(alt.URL)
		t.Logf("плеер %s: %s %s", v.Player, alt.Protocol, au.Host)
	}

	found, err := p.Search(ctx, "Princess Principal", 2)
	if err != nil || len(found) == 0 {
		t.Fatalf("поиск: %v %d", err, len(found))
	}
	t.Logf("поиск: %q", found[0].Title)
}
