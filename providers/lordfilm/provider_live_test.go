package lordfilm_test

// Живая проверка против настоящих сайта и балансера. Выключена по умолчанию:
//
//	KINO_LIVE=1 go test ./providers/lordfilm/ -run Live -v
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

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	prov "github.com/niazleushkin/kino/providers/lordfilm"
)

func liveProvider(t *testing.T) *prov.Provider {
	t.Helper()
	if os.Getenv("KINO_LIVE") == "" {
		t.Skip("живые тесты выключены; включить: KINO_LIVE=1")
	}
	var proxy *url.URL
	if s := os.Getenv("KINO_PROXY"); s != "" {
		proxy, _ = url.Parse(s)
	}
	hc := browserhttp.NewBrowserClient(proxy)
	hc.Timeout = 60 * time.Second
	return prov.New(hc, "")
}

// playable — мастер и первый сегмент открываются с заголовками тикета: так
// их потом потянет шлюз.
func playable(t *testing.T, src dp.Source) {
	t.Helper()
	get := func(u string) []byte {
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		for k, v := range src.Headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", hostOf(u), err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode != 200 {
			t.Fatalf("GET %s: HTTP %d", hostOf(u), resp.StatusCode)
		}
		return b
	}
	master := string(get(src.URL))
	if !strings.HasPrefix(master, "#EXTM3U") {
		t.Fatalf("не плейлист: %.80q", master)
	}
	var variant string
	for _, l := range strings.Split(master, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			variant = l
			break
		}
	}
	base, _ := url.Parse(src.URL)
	vu, _ := base.Parse(variant)
	media := string(get(vu.String()))
	if !strings.Contains(media, "#EXTINF") {
		t.Fatalf("плейлист серии пуст: %.80q", media)
	}
	t.Logf("поток %s: %s, до %s, качества %v", hostOf(src.URL), strings.SplitN(master, "\n", 3)[1],
		src.ExpiresAt.Format(time.TimeOnly), src.Renditions)
}

// subtitled — вариант «Субтитры»: включены субтитры нужного языка, и файл
// открывается с заголовками тикета, как его потом потянет шлюз.
func subtitled(t *testing.T, src dp.Source, lang string) {
	t.Helper()
	var on *dp.TextTrack
	side := src.Sidecars()
	for i := range side {
		if side[i].Default {
			on = &side[i]
		}
	}
	if on == nil || on.Language != lang {
		t.Fatalf("включённые субтитры: ждали %s, есть %+v", lang, side)
	}
	req, _ := http.NewRequest(http.MethodGet, on.URL, nil)
	for k, v := range src.Headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", hostOf(on.URL), err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	if resp.StatusCode != 200 || !strings.HasPrefix(strings.TrimPrefix(string(b), "\ufeff"), "WEBVTT") {
		t.Fatalf("субтитры %s: HTTP %d %.40q", hostOf(on.URL), resp.StatusCode, b)
	}
	t.Logf("субтитры %q из %d, %s", on.Title, len(side), hostOf(on.URL))
}

func hostOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return "?"
	}
	return p.Host
}

func TestLive_SeriesFromSite(t *testing.T) {
	p := liveProvider(t)
	ctx := context.Background()
	d, err := p.Describe(ctx)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	t.Logf("%s (%s) умеет %v", d.Name, d.ProviderID, d.Capabilities)

	// Лента главной: несколько свежих сериалов.
	var got []dp.Title
	err = p.ChangedSince(ctx, time.Now(), func(ti dp.Title) error {
		got = append(got, ti)
		if len(got) >= 3 {
			return context.Canceled
		}
		return nil
	})
	if err != nil && err != context.Canceled {
		t.Fatalf("лента: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("лента пуста")
	}
	for _, ti := range got {
		t.Logf("из ленты: %q %d kp=%s imdb=%s %s", ti.Title, ti.Year, ti.Kinopoisk, ti.IMDB, ti.Kind)
	}

	// «Эта чёртова любовь» — страница, с которой площадку подключали.
	ref := kernel.ProviderRef{ProviderID: prov.ProviderID, ItemID: "0600081315f3d4d1d6198b8481074f"}
	ti, err := p.Title(ctx, ref)
	if err != nil || ti.Kinopoisk != "7946020" || ti.Kind != "series" {
		t.Fatalf("тайтл: %v %+v", err, ti)
	}
	eps, err := p.Episodes(ctx, ref)
	if err != nil || len(eps) < 12 {
		t.Fatalf("серии: %d %v", len(eps), err)
	}
	src, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 2,
		Client: dp.ClientProfile{MaxHeight: 1080, Codecs: []string{"avc1"}}})
	if err != nil {
		t.Fatalf("резолв: %v", err)
	}
	t.Logf("озвучка %s из %+v", src.Variant, src.Variants)
	playable(t, src)

	// «Субтитры»: корейский оригинал и русские субтитры файлом.
	subs, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 2, Variant: "t79",
		Client: dp.ClientProfile{MaxHeight: 1080, Codecs: []string{"avc1"}}})
	if err != nil {
		t.Fatalf("резолв субтитров: %v", err)
	}
	playable(t, subs)
	subtitled(t, subs, "rus")
}

func TestLive_MovieByKinopoisk(t *testing.T) {
	p := liveProvider(t)
	ctx := context.Background()
	// «Матрица»: фильма на сайте нет, у балансера — есть.
	ti, err := p.Lookup(ctx, dp.ExternalIDs{Kinopoisk: "301", IMDB: "tt0133093"})
	if err != nil || ti.Kind != "movie" || ti.IMDB != "tt0133093" {
		t.Fatalf("фильм: %v %+v", err, ti)
	}
	t.Logf("фильм: %q %d", ti.Title, ti.Year)
	// Дубляж, украинская дорожка, «Субтитры» и «Укр. Субтитры» (оригинал с
	// русскими и украинскими субтитрами файлом).
	for _, c := range []struct{ variant, subs string }{{"", ""}, {"t154", ""}, {"t79", "rus"}, {"t237", "ukr"}} {
		src, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ti.Ref, Season: 0, Episode: 1, Variant: c.variant,
			Client: dp.ClientProfile{MaxHeight: 2160, Codecs: []string{"avc1"}}})
		if err != nil {
			t.Fatalf("резолв %q: %v", c.variant, err)
		}
		t.Logf("озвучка %s", src.Variant)
		playable(t, src)
		if c.subs != "" {
			subtitled(t, src, c.subs)
		}
	}
	if _, err := p.Lookup(ctx, dp.ExternalIDs{IMDB: "tt9999999999"}); err == nil {
		t.Fatal("несуществующий номер найден")
	}
}

// Серии только с субтитрами (у свежих дорам других озвучек ещё нет) —
// тоже серии: их отдаёт Episodes, и они играют. Какие это серии, меняется
// каждый день, поэтому ищем среди последних серий свежих сериалов ленты.
func TestLive_SubtitlesOnlyEpisode(t *testing.T) {
	p := liveProvider(t)
	ctx := context.Background()
	var feed []dp.Title
	err := p.ChangedSince(ctx, time.Now(), func(ti dp.Title) error {
		feed = append(feed, ti)
		if len(feed) >= 8 {
			return context.Canceled
		}
		return nil
	})
	if err != nil && err != context.Canceled {
		t.Fatalf("лента: %v", err)
	}
	for _, ti := range feed {
		eps, err := p.Episodes(ctx, ti.Ref)
		if err != nil || len(eps) == 0 {
			continue
		}
		last := eps[len(eps)-1]
		src, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ti.Ref, Season: last.SeasonNo, Episode: last.EpisodeNo,
			Client: dp.ClientProfile{MaxHeight: 1080, Codecs: []string{"avc1"}}})
		if err != nil {
			t.Fatalf("%q s%de%d: %v", ti.Title, last.SeasonNo, last.EpisodeNo, err)
		}
		only := len(src.Variants) > 0
		for _, v := range src.Variants {
			only = only && strings.Contains(strings.ToLower(v.Title), "субтитр")
		}
		if !only {
			continue
		}
		t.Logf("только субтитры: %q s%de%d, файлов субтитров %d", ti.Title, last.SeasonNo, last.EpisodeNo, len(src.Sidecars()))
		playable(t, src)
		return
	}
	t.Skip("в ленте нет свежих серий только с субтитрами")
}
