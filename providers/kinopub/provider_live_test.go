package kinopub_test

// Живая проверка провайдера против настоящего API.
//
// Выключена по умолчанию — нужна реальная авторизация:
//
//	KINO_LIVE=1 go test ./providers/kinopub/ -v
//
// Авторизация подхватывается из хранилища утилиты; токен ниоткуда не
// передаётся и не печатается. Подписанные URL в вывод не идут — только хосты.

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/niazlv/kinopub-downloader/pkg/browserhttp"

	appprov "github.com/niazleushkin/kino/internal/app/provider"
	"github.com/niazleushkin/kino/internal/domain/playback"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	prov "github.com/niazleushkin/kino/providers/kinopub"
)

func liveProvider(t *testing.T) (*prov.Provider, *http.Client) {
	t.Helper()
	if os.Getenv("KINO_LIVE") == "" {
		t.Skip("живые тесты выключены; включить: KINO_LIVE=1")
	}
	// Браузерный отпечаток обязателен: CDN режет по JA3/JA4, и обычный
	// клиент Go под это попадает (ADR-0003).
	var proxy *url.URL
	if s := os.Getenv("KINO_PROXY"); s != "" {
		u, err := url.Parse(s)
		if err != nil {
			t.Fatalf("KINO_PROXY: %v", err)
		}
		proxy = u
	}
	hc := browserhttp.NewBrowserClient(proxy)
	hc.Timeout = 60 * time.Second

	p, err := prov.NewFromStoredSession(context.Background(), hc)
	if err != nil {
		t.Skipf("провайдер не поднялся: %v", err)
	}
	return p, hc
}

func TestLive_ProviderRegistersAndResolves(t *testing.T) {
	p, hc := liveProvider(t)
	ctx := context.Background()

	// 1. Реестр обязан принять провайдера только после проверки контракта.
	reg := appprov.NewRegistry()
	d, err := reg.Register(ctx, p, "default")
	if err != nil {
		t.Fatalf("регистрация: %v", err)
	}
	t.Logf("провайдер %q v%s, api v%d, умеет: %v",
		d.ProviderID, d.ProviderVersion, d.APIMajor, d.Capabilities)
	if !d.Has(dp.CapMultiAudio) {
		t.Fatal("провайдер обязан заявлять поддержку нескольких озвучек")
	}

	// 2. Поиск -> канонизированные внешние ID.
	titles, err := p.Search(ctx, "матрица", 5)
	if err != nil || len(titles) == 0 {
		t.Fatalf("поиск: %v (%d)", err, len(titles))
	}
	var withIMDB int
	for _, ti := range titles {
		if strings.HasPrefix(ti.IMDB, "tt") {
			withIMDB++
		}
	}
	t.Logf("найдено %d, с каноничным imdb %d, первый: %q (%d) kind=%s",
		len(titles), withIMDB, titles[0].Title, titles[0].Year, titles[0].Kind)
	if withIMDB == 0 {
		t.Fatal("ни одного канонизированного imdb — матчинг между площадками не заработает")
	}

	// 3. Эпизоды: фильм тоже отдаётся одним «эпизодом», без ветвления.
	eps, err := p.Episodes(ctx, titles[0].Ref)
	if err != nil || len(eps) == 0 {
		t.Fatalf("эпизоды: %v (%d)", err, len(eps))
	}
	t.Logf("эпизодов %d, первый s%02de%02d %dс",
		len(eps), eps[0].SeasonNo, eps[0].EpisodeNo, eps[0].DurationSec)

	// 4. Резолв через РЕЕСТР — так его видит слой воспроизведения.
	src, err := reg.Resolve(ctx, dp.ResolveRequest{
		Ref: titles[0].Ref, Season: eps[0].SeasonNo, Episode: eps[0].EpisodeNo,
		Client: dp.ClientProfile{Codecs: []string{"avc1"}, MaxHeight: 1080, SupportsHLS: true},
	})
	if err != nil {
		t.Fatalf("резолв: %v", err)
	}
	host := hostOf(src.URL)
	t.Logf("источник: %s хост=%s истекает через %s дорожек=%d субтитров=%d рендишенов=%d",
		src.Protocol, host, time.Until(src.ExpiresAt).Round(time.Hour),
		len(src.Audios), len(src.Subtitles), len(src.Renditions))

	if src.ExpiresAt.IsZero() {
		t.Fatal("источник без срока жизни — тикет нельзя выпустить")
	}
	if len(src.AllowedOrigins) == 0 {
		t.Fatal("источник без allowed_origins — защита от SSRF пуста")
	}
	if len(src.Headers) != 0 {
		t.Fatalf("ожидались пустые заголовки (фаза 0), получено %d", len(src.Headers))
	}
	if len(src.Audios) < 2 {
		t.Fatalf("дорожек %d — для этого контента должно быть больше", len(src.Audios))
	}
	// Подписи дорожек должны различать озвучки, а не повторять язык.
	seen := map[string]bool{}
	for _, a := range src.Audios {
		seen[a.Title] = true
	}
	if len(seen) < 2 {
		t.Fatalf("подписи дорожек не различаются: %v", seen)
	}

	// 5. Ссылка ОБЯЗАНА проходить проверку тикета — иначе gateway её отвергнет.
	up := playback.Upstream{AllowedOrigins: src.AllowedOrigins}
	if !up.OriginAllowed(host) {
		t.Fatalf("хост %q не проходит собственный allowed_origins %v", host, src.AllowedOrigins)
	}

	// 6. И, наконец, ссылка должна ИГРАТЬ: тянем мастер тем же транспортом,
	// каким её будет тянуть gateway.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("мастер-плейлист: %v", err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 4096)
	n, _ := resp.Body.Read(buf)
	body := string(buf[:n])
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("мастер-плейлист: код %d", resp.StatusCode)
	}
	if !strings.HasPrefix(strings.TrimSpace(body), "#EXTM3U") {
		t.Fatalf("это не HLS-манифест: %.60q", body)
	}
	t.Logf("мастер-плейлист играбелен: код %d, %d байт прочитано, дорожек в манифесте %d",
		resp.StatusCode, n, strings.Count(body, "#EXT-X-MEDIA:TYPE=AUDIO"))
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
