package animegofr_test

// Живая проверка против настоящей площадки. Выключена по умолчанию:
//
//	KINO_LIVE=1 go test ./providers/animegofr/ -v
//
// Kodik отвечает только российскому адресу: с машины за иностранным VPN
// его варианты отвалятся, а CVH — останется. Подписанные адреса в вывод не
// идут — только хосты.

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
	prov "github.com/niazleushkin/kino/providers/animegofr"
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

	d, err := p.Describe(ctx)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	t.Logf("%s (%s) умеет %v", d.Name, d.ProviderID, d.Capabilities)

	// «Принцесса-медуза»: у kinopub её нет — ради таких и нужна площадка.
	ref := kernel.ProviderRef{ProviderID: prov.ProviderID, ItemID: "1876"}
	ti, err := p.Title(ctx, ref)
	if err != nil {
		t.Fatalf("title: %v", err)
	}
	t.Logf("тайтл: %q год=%d сезон=%d mal=%s вид=%s жанры=%v", ti.Title, ti.Year, ti.SeasonNo, ti.MAL, ti.Kind, ti.Genres)
	if ti.MAL != "8129" || ti.SeasonNo != 1 || ti.Year != 2010 {
		t.Fatalf("метаданные: %+v", ti)
	}

	eps, err := p.Episodes(ctx, ref)
	if err != nil || len(eps) != 11 {
		t.Fatalf("серии: %d %v", len(eps), err)
	}
	if !eps[0].DurationApprox {
		t.Fatal("длительность со страницы выдана за точную длину серии")
	}

	src, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 3,
		Client: dp.ClientProfile{MaxHeight: 1080, SupportsHLS: true}})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	u, _ := url.Parse(src.URL)
	t.Logf("поток: %s хост=%s origins=%v вариант=%s из %d, срок через %s",
		src.Protocol, u.Host, src.AllowedOrigins, src.Variant, len(src.Variants), time.Until(src.ExpiresAt).Round(time.Minute))
	for _, v := range src.Variants {
		t.Logf("  вариант %-24s %s (%s)", v.ID, v.Title, v.Player)
	}

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	for k, v := range src.Headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("плейлист: %v", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(string(body), "#EXTM3U") {
		t.Fatalf("плейлист HTTP %d: %.80q", resp.StatusCode, body)
	}

	// Явный выбор другой озвучки — ровно она или отказ.
	for _, v := range src.Variants {
		if v.ID == src.Variant {
			continue
		}
		alt, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 3, Variant: v.ID,
			Client: dp.ClientProfile{MaxHeight: 720, SupportsHLS: true}})
		if err != nil {
			t.Logf("вариант %s не отдался: %v", v.ID, err)
			continue
		}
		if alt.Variant != v.ID {
			t.Fatalf("просили %s, выдали %s", v.ID, alt.Variant)
		}
		au, _ := url.Parse(alt.URL)
		t.Logf("вариант %s -> %s", v.ID, au.Host)
		break
	}

	// Разметка пропуска Kodik: у каждой серии своя, со страницы серии.
	// Есть она не у всякой озвучки — пусто не ошибка, но и разметка, и
	// отказ видны в выводе.
	for _, v := range src.Variants {
		if !strings.HasPrefix(v.ID, "kodik:") {
			continue
		}
		for _, ep := range []int{1, 3} {
			segs, err := p.Segments(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: ep, Variant: v.ID})
			t.Logf("разметка %s e%d: %+v %v", v.ID, ep, segs, err)
		}
		break
	}

	found, err := p.Search(ctx, "Kuragehime", 3)
	if err != nil || len(found) == 0 {
		t.Fatalf("поиск: %v %d", err, len(found))
	}
	t.Logf("поиск: %q", found[0].Title)
}

// TestLive_KodikSegments — разметка пропуска Kodik со страниц серий.
// Kodik отвечает только российскому адресу: гонять с сервера.
//
//	KINO_LIVE=1 KINO_ITEM=653 go test ./providers/animegofr/ -run KodikSegments -v
func TestLive_KodikSegments(t *testing.T) {
	if os.Getenv("KINO_LIVE") == "" {
		t.Skip("живые тесты выключены; включить: KINO_LIVE=1")
	}
	item := os.Getenv("KINO_ITEM")
	if item == "" {
		item = "653"
	}
	hc := browserhttp.NewBrowserClient(nil)
	hc.Timeout = 60 * time.Second
	p := prov.New(hc)
	ctx := context.Background()
	ref := kernel.ProviderRef{ProviderID: prov.ProviderID, ItemID: item}

	src, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 1,
		Client: dp.ClientProfile{MaxHeight: 720, SupportsHLS: true}})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	t.Logf("e1: вариант %s, разметка с потоком %+v", src.Variant, src.Segments)
	n := 0
	for _, v := range src.Variants {
		if !strings.HasPrefix(v.ID, "kodik:") {
			continue
		}
		for _, ep := range []int{1, 2, 3} {
			segs, err := p.Segments(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: ep, Variant: v.ID})
			t.Logf("%s (%s) e%d: %+v %v", v.ID, v.Title, ep, segs, err)
			if len(segs) > 0 {
				n++
			}
		}
		if n > 0 {
			break
		}
	}
	if n == 0 {
		t.Fatal("ни у одной озвучки Kodik разметки не нашлось")
	}
}
