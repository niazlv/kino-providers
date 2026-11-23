package lordfilm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

const tokenMovie = "0600081315f3d4d1d6198b8481074f"

// fakeSite — сайт, API балансера и его плеер одним сервером, на снятых
// ответах. Все страницы сезонов отдают одну и ту же: у неё тот же
// token_movie, как у сезонов одного сериала.
type fakeSite struct {
	srv     *httptest.Server
	pages   atomic.Int32
	players atomic.Int32
	// paged — у ленты три страницы: на второй сериал, которого нет ни на
	// первой, ни в карте сайта, третья пуста.
	paged bool
	seen  sync.Map
	// apiTime — «time» в ответах API балансера вместо снятого.
	apiTime string
	// lists — API отдаёт списки каталога и ленту серий (снятые 2026-11-15);
	// без флага — отвечает на них «not movie», как API без списков.
	lists bool
	// listReqs — запрошенные страницы списков и ленты: «movie/1», «last/2».
	listReqs sync.Map
}

// fixtureToken — токен партнёра в снятых страницах и ответах API (testdata):
// настоящий заменён фиктивным той же длины.
const fixtureToken = "fixturealloha00000000000000000"

var apiTimeRe = regexp.MustCompile(`"time": (null|"[^"]*")`)

func newFakeSite(t *testing.T) *fakeSite {
	f := &fakeSite{}
	host := func(s string) string {
		s = strings.ReplaceAll(s, "https://www.lordtvserials.ru", f.srv.URL)
		return strings.ReplaceAll(s, "https://play.hideogenius.com", f.srv.URL+"/p")
	}
	api := func(name string) []byte {
		s := host(fixture(t, name))
		if f.apiTime != "" {
			s = apiTimeRe.ReplaceAllString(s, `"time": "`+f.apiTime+`"`)
		}
		return []byte(s)
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/api/":
			if q.Get("token") != fixtureToken {
				_, _ = w.Write([]byte(`{"status":"error","error_info":"bad token"}`))
				return
			}
			if f.lists && (q.Get("list") != "" || q.Get("last") != "") {
				name := q.Get("list")
				if name == "" {
					name = "last"
				}
				f.listReqs.Store(name+"/"+q.Get("page"), true)
				fx := map[string]string{
					"movie": "alloha_list_movie.json", "serial": "alloha_list_serial.json",
					"anime": "alloha_list_anime.json", "last": "alloha_last.json",
				}[name]
				if fx == "" || q.Get("page") != "1" {
					_, _ = w.Write([]byte(`{"status":"success","data":[],"next_page":null,"prev_page":1}`))
					return
				}
				_, _ = w.Write(api("../embeds/testdata/" + fx))
				return
			}
			// Сериал из ленты свежих серий перечитывается по token_movie.
			if q.Get("token_movie") == tokenMovie || q.Get("kp") == "7946020" ||
				(f.lists && q.Get("token_movie") == "b1d779d76722db52b053a358db4fe4") {
				_, _ = w.Write(api("../embeds/testdata/alloha_api_serial.json"))
				return
			}
			if q.Get("kp") == "301" || q.Get("name") == "Матрица" {
				_, _ = w.Write(api("../embeds/testdata/alloha_api_movie.json"))
				return
			}
			_, _ = w.Write([]byte(fixture(t, "../embeds/testdata/alloha_api_notfound.json")))
		case r.URL.Path == "/p/":
			if r.Header.Get("Referer") == "" {
				w.WriteHeader(404)
				return
			}
			f.players.Add(1)
			_, _ = w.Write([]byte(fixture(t, "../embeds/testdata/alloha_player_serial.html")))
		case strings.HasPrefix(r.URL.Path, "/bnsi/movies/"):
			if _, sign, _ := strings.Cut(r.Header.Get("Borth"), "|"); sign == "" {
				w.WriteHeader(404)
				return
			}
			// s1e3 LE-Vitation и её «Субтитры» (файл-дорожки LE-Vitation):
			// русская озвучка, корейский оригинал и субтитры файлами.
			if id := strings.TrimPrefix(r.URL.Path, "/bnsi/movies/"); id == "1600183" || id == "1601495" {
				_, _ = w.Write([]byte(fixture(t, "../embeds/testdata/alloha_bnsi_serial_subs.json")))
				return
			}
			_, _ = w.Write([]byte(fixture(t, "../embeds/testdata/alloha_bnsi_serial.json")))
		case r.URL.Path == "/index.php" && q.Get("do") == "search":
			if q.Get("story") == "Эта чёртова любовь" {
				_, _ = w.Write([]byte(host(fixture(t, "testdata/search.html"))))
				return
			}
			_, _ = w.Write([]byte(`<html><body>К сожалению, поиск по сайту не дал никаких результатов.</body></html>`))
		case r.URL.Path == "/sitemap.xml":
			_, _ = w.Write([]byte(host(fixture(t, "testdata/sitemap.xml"))))
		case f.paged && r.URL.Path == "/":
			pager := `<div class="pagination__pages"><span>1</span> <a href="` + f.srv.URL + `/page/2/">2</a> <a href="` + f.srv.URL + `/page/3/">3</a></div>`
			_, _ = w.Write([]byte(host(fixture(t, "testdata/home.html")) + pager))
		case f.paged && r.URL.Path == "/page/2/":
			_, _ = w.Write([]byte(`<div id='dle-content'><div class="item item-main item-card"><a href="` + f.srv.URL +
				`/deep-sezon-1" class="item-main__title flex-1">Глубоко, Сезон 1</a><div class="item__label">1 сезон все серии</div></div></div>`))
		case f.paged && strings.HasPrefix(r.URL.Path, "/page/"):
			_, _ = w.Write([]byte(`<div id='dle-content'></div>`))
		case r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, "/page/"):
			_, _ = w.Write([]byte(host(fixture(t, "testdata/home.html"))))
		case r.URL.Path == "/2099-season":
			_, _ = w.Write([]byte(host(fixture(t, "testdata/season_page_kodik.html"))))
		default:
			f.seen.Store(r.URL.Path, true)
			f.pages.Add(1)
			_, _ = w.Write([]byte(host(fixture(t, "testdata/season_page.html"))))
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSite) provider() *Provider {
	p := newProvider(f.srv.Client(), "", f.srv.URL, f.srv.URL+"/api")
	// Как сборка с запасным токеном (-ldflags … defaultToken): со страниц
	// сайта токен по-прежнему сверяется.
	p.alloha.SetToken(fixtureToken)
	// Паузы вежливости в тесте только тормозят.
	p.c.SetHostGap("127.0.0.1", 0)
	return p
}

// Сборка без запасного токена (публичные исходники): Describe сначала берёт
// токен со страницы сайта и только потом проверяет балансер.
func TestProvider_DescribeWithoutDefaultTokenTakesSiteToken(t *testing.T) {
	f := newFakeSite(t)
	p := newProvider(f.srv.Client(), "", f.srv.URL, f.srv.URL+"/api")
	p.c.SetHostGap("127.0.0.1", 0)
	if p.alloha.Token() != "" {
		t.Fatalf("в исходниках запасной токен должен быть пуст, есть %q", p.alloha.Token())
	}
	if _, err := p.Describe(context.Background()); err != nil {
		t.Fatalf("Describe: %v", err)
	}
	if got := p.alloha.Token(); got != fixtureToken {
		t.Fatalf("токен со страницы сайта: %q", got)
	}
}

func TestProvider_FullWalkAndMetadata(t *testing.T) {
	f := newFakeSite(t)
	p := f.provider()
	ctx := context.Background()

	var got []dp.Title
	if err := p.ChangedSince(ctx, time.Time{}, func(ti dp.Title) error {
		got = append(got, ti)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Все сезоны — один сериал: один тайтл, а страниц открыто по одной на
	// сериал (ozark — одна на два сезона), Kodik пропущен.
	if len(got) != 1 {
		t.Fatalf("тайтлов %d: %+v", len(got), got)
	}
	ti := got[0]
	if ti.Ref != (kernel.ProviderRef{ProviderID: ProviderID, ItemID: tokenMovie}) || ti.Kind != "series" ||
		ti.IMDB != "tt36955608" || ti.Kinopoisk != "7946020" || ti.Year != 2026 || ti.SeasonNo != 0 ||
		ti.Title != "Эта чёртова любовь / Ireon yeot gateun sarang" || ti.Poster == "" {
		t.Fatalf("тайтл: %+v", ti)
	}
	// Лента: 4 карточки; карта: ozark ×2 (одна страница), v-luchshem-mire,
	// bezdna ×2 (разные сериалы), 2099 (Kodik — отдельным путём).
	if n := f.pages.Load(); n != 4+4 {
		t.Fatalf("открыто страниц сезонов: %d", n)
	}

	eps, err := p.Episodes(ctx, ti.Ref)
	if err != nil || len(eps) != 12 || eps[0].SeasonNo != 1 || eps[0].EpisodeNo != 1 || eps[11].EpisodeNo != 12 {
		t.Fatalf("серии: %v %+v", err, eps)
	}
	// Длительность у балансера одна на тайтл: у серии это оценка, и точную
	// длину от другой площадки она заменять не должна.
	for _, e := range eps {
		if !e.DurationApprox {
			t.Fatalf("длительность серии выдана за точную: %+v", e)
		}
	}
}

// Полный обход идёт по всей ленте, а не по первым страницам: вышедший
// целиком сериал уезжает вглубь, а в карту сайта ещё не попал.
func TestProvider_FullWalkCoversWholeListing(t *testing.T) {
	f := newFakeSite(t)
	f.paged = true
	p := f.provider()
	if err := p.ChangedSince(context.Background(), time.Time{}, func(dp.Title) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.seen.Load("/deep-sezon-1"); !ok {
		t.Fatal("сериал со второй страницы ленты не открыт")
	}
	if _, ok := f.seen.Load("/ozark-sezon-1-hd"); !ok {
		t.Fatal("карта сайта не пройдена после ленты")
	}
}

// «time» балансера у мини-сериалов — общая длина: у «Ночного
// администратора» было 5 ч 58 мин на каждую из 12 серий. Такая оценка
// выбрасывается, а настоящие длинные серии и фильмы остаются как есть.
func TestProvider_EpisodeDurationEstimate(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		time, kp string
		want     int
	}{
		{"05:58", "7946020", 0},
		{"03:01", "7946020", 0},
		{"03:00", "7946020", 180 * 60},
		{"02:00", "7946020", 120 * 60}, // турецкие серии
		{"03:29", "301", 209 * 60},     // фильм длиннее трёх часов
	} {
		f := newFakeSite(t)
		f.apiTime = c.time
		p := f.provider()
		ti, err := p.Lookup(ctx, dp.ExternalIDs{Kinopoisk: c.kp})
		if err != nil {
			t.Fatal(err)
		}
		eps, err := p.Episodes(ctx, ti.Ref)
		if err != nil || len(eps) == 0 {
			t.Fatalf("%s: серии: %v %+v", c.time, err, eps)
		}
		for _, e := range eps {
			if e.DurationSec != c.want {
				t.Fatalf("%s у %s: s%de%d длится %d с, ожидалось %d", c.time, ti.Kind, e.SeasonNo, e.EpisodeNo, e.DurationSec, c.want)
			}
		}
	}
}

func TestLastPage(t *testing.T) {
	doc := `<div class="pagination__pages d-flex jc-center"><span>1</span> <a href="https://x/page/2/">2</a> ` +
		`<span class="nav_ext">...</span> <a href="https://x/page/321/">321</a></div>`
	if n := lastPage(doc); n != 321 {
		t.Fatalf("последняя страница %d", n)
	}
	if n := lastPage("<div></div>"); n != 1 {
		t.Fatalf("без пагинации %d", n)
	}
}

func TestProvider_Resolve(t *testing.T) {
	f := newFakeSite(t)
	p := f.provider()
	ctx := context.Background()
	ref := kernel.ProviderRef{ProviderID: ProviderID, ItemID: tokenMovie}

	src, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 3, Client: dp.ClientProfile{MaxHeight: 720}})
	if err != nil {
		t.Fatal(err)
	}
	// По умолчанию — озвучка, которую плеер балансера ставит первой.
	if src.Variant != "t126" || src.Protocol != "HLS" || !src.Passthrough || !src.DropOutsideOrigins {
		t.Fatalf("источник: %+v", src)
	}
	// 720p — второй мастер в ответе (SIGNED2).
	if !strings.Contains(src.URL, "vkvideo.cloud/1/SIGNED2/") || src.AllowedOrigins[0] != "vkvideo.cloud" ||
		src.Headers["Origin"] != f.srv.URL || len(src.Renditions) != 4 {
		t.Fatalf("поток: %+v", src)
	}
	// «Субтитры» — последним вариантом: озвучки раньше, как у плеера
	// балансера. У SoftBox своих субтитров нет.
	if len(src.Variants) != 3 || src.Variants[2].ID != "t79" || len(src.Subtitles) != 0 {
		t.Fatalf("варианты: %+v, субтитры %+v", src.Variants, src.Subtitles)
	}

	byLabel, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 3, VariantLabel: "le vitation"})
	if err != nil || byLabel.Variant != "t389" {
		t.Fatalf("по подписи: %v %+v", err, byLabel.Variant)
	}
	// У озвучки субтитры есть, но не включены: она и так по-русски. Играет
	// её дорожка (первая, 1080p — SIGNED1), а не оригинал.
	if len(byLabel.Subtitles) != 3 || byLabel.Subtitles[0].Default || !byLabel.Subtitles[0].Sidecar ||
		!strings.Contains(byLabel.URL, "/SIGNED1/") {
		t.Fatalf("озвучка LE-Vitation: %s %+v", byLabel.URL, byLabel.Subtitles)
	}

	// «Субтитры» — корейский оригинал (дорожка файла LE-Vitation) и русские
	// субтитры файлом, включённые сразу.
	subs, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 1, Episode: 3, Variant: "t79",
		Client: dp.ClientProfile{MaxHeight: 720}})
	if err != nil || subs.Variant != "t79" || !strings.Contains(subs.URL, "/SIGNED6/") {
		t.Fatalf("субтитры: %v %+v", err, subs)
	}
	side := subs.Sidecars()
	if len(side) != 3 || !side[0].Default || side[0].Language != "rus" || side[1].Default || side[2].Default ||
		!strings.HasSuffix(side[0].URL, "/sub_rus-1.vtt") || side[0].Title != "(Russian) Netflix" {
		t.Fatalf("файлы субтитров: %+v", side)
	}
	if !slices.Contains(subs.AllowedOrigins, "vkvideo.cloud") || len(subs.AllowedOrigins) != 1 {
		t.Fatalf("origins: %v", subs.AllowedOrigins)
	}
	if _, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: 2, Episode: 1}); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("нет такого сезона: %v", err)
	}
	// Страница плеера — заново на каждый резолв: подпись одноразовая.
	if n := f.players.Load(); n != 3 {
		t.Fatalf("страниц плеера: %d", n)
	}
}

func TestProvider_LookupAndSearch(t *testing.T) {
	f := newFakeSite(t)
	p := f.provider()
	ctx := context.Background()

	ti, err := p.Lookup(ctx, dp.ExternalIDs{Kinopoisk: "301", IMDB: "tt0133093"})
	if err != nil || ti.Kind != "movie" || ti.IMDB != "tt0133093" || ti.Ref.ItemID != "72d249c8bf37235f677d74abdd14db" {
		t.Fatalf("фильм: %v %+v", err, ti)
	}
	eps, err := p.Episodes(ctx, ti.Ref)
	if err != nil || len(eps) != 1 || eps[0].SeasonNo != 0 || eps[0].EpisodeNo != 1 ||
		eps[0].DurationSec != 136*60 || !eps[0].DurationApprox {
		t.Fatalf("серии фильма: %v %+v", err, eps)
	}
	if _, err := p.Lookup(ctx, dp.ExternalIDs{Kinopoisk: "1", IMDB: "tt1"}); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("нет у балансера: %v", err)
	}

	found, err := p.Search(ctx, "нет такого", 10)
	if err != nil || len(found) != 0 {
		// Не нашёл балансер — пусто, а не ошибка.
		t.Fatalf("поиск мимо: %v %+v", err, found)
	}
	// Сериал находит сайт, а одноимённое у балансера (здесь — ничего) не
	// мешает.
	found, err = p.Search(ctx, "Эта чёртова любовь", 10)
	if err != nil || len(found) != 1 || found[0].Kinopoisk != "7946020" {
		t.Fatalf("поиск сериала: %v %+v", err, found)
	}
	// Фильма на сайте нет — находит балансер.
	found, err = p.Search(ctx, "Матрица", 10)
	if err != nil || len(found) != 1 || found[0].Kind != "movie" || found[0].IMDB != "tt0133093" {
		t.Fatalf("поиск фильма: %v %+v", err, found)
	}
}

func TestProvider_Delta(t *testing.T) {
	f := newFakeSite(t)
	p := f.provider()
	ctx := context.Background()
	count := func() int {
		n := 0
		if err := p.ChangedSince(ctx, time.Now(), func(dp.Title) error { n++; return nil }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 1 {
		t.Fatalf("первый проход по ленте: %d", n)
	}
	// Отметки серий не сменились — открывать нечего.
	before := f.pages.Load()
	if n := count(); n != 0 || f.pages.Load() != before {
		t.Fatalf("второй проход: %d тайтлов, страниц %d→%d", n, before, f.pages.Load())
	}
}

func TestAudioFor(t *testing.T) {
	m, err := embeds.ParseAllohaMedia([]byte(fixture(t, "../embeds/testdata/alloha_bnsi_movie.json")))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		f    embeds.AllohaFile
		want int
	}{
		{embeds.AllohaFile{Translation: "Дублированный"}, 0},
		{embeds.AllohaFile{Translation: "Украинский", BaseID: "1"}, 2},
		{embeds.AllohaFile{Translation: "Оригинальный", BaseID: "1"}, 3},
		{embeds.AllohaFile{Translation: "Дублированный", BaseID: "1"}, 0},
		{embeds.AllohaFile{Translation: "Что-то своё", BaseID: "1"}, 0},
		// Субтитры — оригинал с подписями, «Укр.» — тоже, а не украинская.
		{embeds.AllohaFile{Translation: "Субтитры", BaseID: "1"}, 3},
		{embeds.AllohaFile{Translation: "Укр. Субтитры", BaseID: "1"}, 3},
		// Свой файл «Субтитров» (подписи вшиты в кадр) — его единственная.
		{embeds.AllohaFile{Translation: "Субтитры"}, 0},
	}
	for _, c := range cases {
		if got := audioFor(c.f, m.Audios); got != c.want {
			t.Errorf("%s: дорожка %d, ждали %d", c.f.Translation, got, c.want)
		}
	}
}
