package anidub

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Страницы сняты с online.anidub.com 2026-10-03.
func TestParseTitlePage_NewLayout(t *testing.T) {
	p, ok := parseTitlePage("12460", fixture(t, "title_12460_new.html"))
	if !ok {
		t.Fatal("не разобрана")
	}
	if p.Title != "Монолог фармацевта" || p.Original != "Kusuriya no Hitorigoto" || p.Season != 3 ||
		p.Year != 2026 || p.Movie || p.Done != 1 || p.Total != 24 || p.finished() {
		t.Fatalf("метаданные: %+v", p)
	}
	if !strings.Contains(p.Player, "index.php?v=/s11/309bbaa7f4e619d144f5cedd6a8fd951&playlist") {
		t.Fatalf("плеер: %q", p.Player)
	}
	if !strings.HasPrefix(p.Plot, "Столица медленно залечивает раны") {
		t.Fatalf("описание без SEO-заголовка: %.60q", p.Plot)
	}
	if len(p.Genres) != 2 || p.Genres[0] != "Драма" {
		t.Fatalf("жанры: %v", p.Genres)
	}
	if !strings.HasSuffix(p.Poster, "poster-monolog-farmacevta_s3.jpg") {
		t.Fatalf("постер: %q", p.Poster)
	}
}

func TestParseTitlePage_OldLayout(t *testing.T) {
	p, ok := parseTitlePage("11781", fixture(t, "title_11781_old.html"))
	if !ok {
		t.Fatal("не разобрана")
	}
	if p.Title != "Провожающая в последний путь Фрирен" || p.Original != "Sousou no Frieren" ||
		p.seasonNo() != 1 || p.Year != 2023 || !p.finished() || p.Total != 28 {
		t.Fatalf("метаданные: %+v", p)
	}
	// Первая вкладка — свой плеер, Sibnet по сериям за ней не берётся.
	if !strings.Contains(p.Player, "index.php?v=/s3/ac29a4906864e27f2c1016be583f39e3") {
		t.Fatalf("плеер: %q", p.Player)
	}
}

func TestParseTitlePage_Movie(t *testing.T) {
	p, ok := parseTitlePage("11711", fixture(t, "title_11711_movie.html"))
	if !ok || !p.Movie || p.seasonNo() != 0 {
		t.Fatalf("фильм: %+v", p)
	}
	ti := toTitle(p)
	if ti.Kind != "movie" || !strings.Contains(ti.Title, " / Tensei shitara Slime") {
		t.Fatalf("тайтл: %+v", ti)
	}
}

func TestParsePlayer(t *testing.T) {
	pl, ok := parsePlayer("https://player26.example", fixture(t, "player_11781.html"))
	if !ok || len(pl.Episodes) != 28 || pl.TTLSec != 7200 {
		t.Fatalf("плеер: %d серий, ttl %d", len(pl.Episodes), pl.TTLSec)
	}
	e := pl.Episodes[1]
	if e.Number != 2 || e.Link != "/s1/ea4bd80a709d872ebae6ba6bcbd2c5ea" ||
		e.Poster != "assets/thumb/ea4bd80a709d872ebae6ba6bcbd2c5ea.jpg" {
		t.Fatalf("серия: %+v", e)
	}
	// У фильма серия одна, «0 серия».
	pl, ok = parsePlayer("https://player26.example", fixture(t, "player_11711_movie.html"))
	if !ok || len(pl.Episodes) != 1 || pl.Episodes[0].Number != 0 {
		t.Fatalf("фильм: %+v", pl.Episodes)
	}
}

// fakeSite — сайт и плеер на одном тест-сервере.
func fakeSite(t *testing.T) *Provider {
	t.Helper()
	srv := fakeServer(t)
	p := New(srv.Client(), srv.URL)
	p.c.SetHostGap("127.0.0.1", 0) // вежливая пауза нужна площадке, не тесту
	return p
}

func fakeServer(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := func(name string) {
			// Адрес плеера в странице — настоящий; подменяем на тест-сервер.
			s := strings.ReplaceAll(fixture(t, name), "https://player26.ladonyvesna2005.info", srv.URL)
			_, _ = w.Write([]byte(s))
		}
		switch {
		case r.URL.Path == "/index.php" && r.URL.Query().Get("newsid") == "11781":
			page("title_11781_old.html")
		case r.URL.Path == "/index.php" && r.URL.Query().Get("newsid") == "12460":
			page("title_12460_new.html")
		case r.URL.Path == "/index.php" && r.URL.Query().Get("do") == "search":
			page("search_friren.html")
		case r.URL.Path == "/index.php" && r.URL.Query().Get("v") == "/s3/ac29a4906864e27f2c1016be583f39e3":
			page("player_11781.html")
		case r.URL.Path == "/":
			page("feed_page1.html")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestEpisodesAndResolve(t *testing.T) {
	p := fakeSite(t)
	ctx := context.Background()
	ref := kernel.ProviderRef{ProviderID: ProviderID, ItemID: "11781"}
	eps, err := p.Episodes(ctx, ref)
	if err != nil || len(eps) != 28 {
		t.Fatalf("серии: %d %v", len(eps), err)
	}
	if eps[1].EpisodeNo != 2 || !strings.HasSuffix(eps[1].Thumbnail, "/assets/thumb/ea4bd80a709d872ebae6ba6bcbd2c5ea.jpg") {
		t.Fatalf("серия 2: %+v", eps[1])
	}

	src, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(src.URL, "/vid.php?v=%2Fs1%2Fea4bd80a709d872ebae6ba6bcbd2c5ea") || src.Variant != variantID {
		t.Fatalf("поток: %s вариант %s", src.URL, src.Variant)
	}
	// CDN без Referer/Origin плеера и браузерного User-Agent отвечает 403.
	if src.Headers["Referer"] == "" || src.Headers["Origin"] == "" || !strings.HasPrefix(src.Headers["User-Agent"], "Mozilla/") {
		t.Fatalf("заголовки: %v", src.Headers)
	}
	if len(src.Variants) != 1 || src.Variants[0].Title != "AniDUB" {
		t.Fatalf("варианты: %+v", src.Variants)
	}
	if time.Until(src.ExpiresAt) > 2*time.Hour || time.Until(src.ExpiresAt) < time.Hour {
		t.Fatalf("срок: %v", time.Until(src.ExpiresAt))
	}

	if _, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 99}); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("нет серии: %v", err)
	}
}

func TestSearchAndFeed(t *testing.T) {
	p := fakeSite(t)
	ctx := context.Background()
	found, err := p.Search(ctx, "Фрирен", 5)
	if err != nil {
		t.Fatal(err)
	}
	// Вторая находка (12294) в фикстурах не сохранена — её страница
	// отвечает 404 и пропускается.
	if len(found) != 1 || found[0].Ref.ItemID != "11781" || found[0].Original != "Sousou no Frieren" {
		t.Fatalf("поиск: %+v", found)
	}

	var got []string
	if err := p.ChangedSince(ctx, time.Now().Add(-time.Hour), func(t dp.Title) error {
		got = append(got, t.Ref.ItemID)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Из ленты в фикстурах есть только 12460.
	if len(got) != 1 || got[0] != "12460" {
		t.Fatalf("лента: %v", got)
	}
}

// Основной домен из России молчит: площадка уходит на зеркало и
// запоминает его, а «нет такой записи» с зеркала — ответ, а не повод
// перебирать дальше.
func TestMirrors(t *testing.T) {
	good := fakeServer(t)
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close() // соединение отвергается — как недоступный домен

	p := New(good.Client(), deadURL+","+good.URL)
	p.c.SetHostGap("127.0.0.1", 0)
	ctx := context.Background()
	if _, err := p.Describe(ctx); err != nil {
		t.Fatalf("describe: %v", err)
	}
	if p.current() != good.URL {
		t.Fatalf("зеркало не запомнено: %s", p.current())
	}
	if _, err := p.Title(ctx, kernel.ProviderRef{ProviderID: ProviderID, ItemID: "999"}); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("нет записи: %v", err)
	}
}

// В общем списке озвучек площадка — одна студия, и она сходится с AniDUB
// у CVH (ADR-0011); серии нет — нет и озвучки.
func TestVoices(t *testing.T) {
	p := fakeSite(t)
	ref := kernel.ProviderRef{ProviderID: ProviderID, ItemID: "11781"}
	vs, err := p.Voices(context.Background(), ref, 1, 2)
	if err != nil || len(vs) != 1 || dp.VoiceKey(vs[0].Title) != dp.VoiceKey("AniDUB") || vs[0].Variant != variantID {
		t.Fatalf("озвучки: %+v %v", vs, err)
	}
	if _, err := p.Voices(context.Background(), ref, 1, 99); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("нет серии: %v", err)
	}
}
