package jutsu

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

// Ответы api.yani.tv сохранены 2026-11-15 с российского адреса; видео
// сериала урезаны до двух серий.

func yummyFixture(t *testing.T, name string) yummyAnime {
	t.Helper()
	var r struct {
		Response yummyAnime `json:"response"`
	}
	if err := json.Unmarshal([]byte(load(t, name)), &r); err != nil {
		t.Fatal(err)
	}
	return r.Response
}

func TestYummy_Series(t *testing.T) {
	a := yummyFixture(t, "yummy_anime_23369.json")
	pg := yummyPage(a)
	if pg.ID != "23369" || pg.Title != "Тёмная луна: Кровавый алтарь" || pg.Season != 0 || pg.Movie {
		t.Fatalf("заголовок: %+v", pg)
	}
	// original у API — первоисточник («Манхва»); оригинальное название —
	// первое латиницей из прочих, японское с иероглифами — нет.
	if pg.Original != "Dark Moon: Dal-ui Jedan" || slices.Contains(pg.AltTitles, "Манхва") || len(pg.AltTitles) != 4 {
		t.Fatalf("названия: %q %q", pg.Original, pg.AltTitles)
	}
	if pg.MAL != "59853" || pg.KP != "" || pg.Year != 2026 || !pg.Finished || pg.Aired != 12 || len(pg.Genres) != 6 {
		t.Fatalf("поля: %+v", pg)
	}
	if !strings.HasPrefix(pg.Poster, "https://imgproxy.yani.tv/posters/") {
		t.Fatalf("постер %q", pg.Poster)
	}
	// Серии и их длина — из видео: у второй серии половина видео без
	// длины, они не сбивают медиану.
	if !slices.Equal(pg.EpisodeNums, []int{1, 2}) || pg.EpisodeSecs[1] != 1424 || pg.EpisodeSecs[2] != 1424 {
		t.Fatalf("серии %v, длина %v", pg.EpisodeNums, pg.EpisodeSecs)
	}

	pls := yummyPlayers(yummyItem{pg: pg, videos: a.Videos}, 1)
	if pls.MAL != "59853" || pls.CVHPub != yummyCVHPub || pls.Referer != "https://yummyani.me/" {
		t.Fatalf("CVH: %+v", pls)
	}
	// Kodik — без translations=false: озвучки выбирает резолв.
	k, _ := url.Parse(pls.Kodik)
	if k.Scheme != "https" || k.Host != "kodikplayer.com" || !strings.HasPrefix(k.Path, "/season/116579/") ||
		k.Query().Has("translations") || k.Query().Get("episode") != "1" {
		t.Fatalf("Kodik: %s", pls.Kodik)
	}
	al, _ := url.Parse(pls.Alloha)
	if al.Scheme != "https" || al.Host != "alloha.yani.tv" || al.Query().Get("episode") != "1" || al.Query().Get("season") != "1" {
		t.Fatalf("Alloha: %s", pls.Alloha)
	}
	if two := yummyPlayers(yummyItem{pg: pg, videos: a.Videos}, 2); !strings.Contains(two.Kodik, "episode=2") || !strings.Contains(two.Alloha, "episode=2") {
		t.Fatalf("вторая серия: %+v", two)
	}
	if none := yummyPlayers(yummyItem{pg: pg, videos: a.Videos}, 3); !none.empty() {
		t.Fatalf("у третьей серии нет видео, а плееры есть: %+v", none)
	}
}

func TestYummy_Movie(t *testing.T) {
	a := yummyFixture(t, "yummy_anime_1463_movie.json")
	pg := yummyPage(a)
	if !pg.Movie || pg.Title != "Твоё имя" || pg.Original != "Kimi no Na wa." || pg.MAL != "32281" || pg.KP != "958722" || pg.Year != 2016 {
		t.Fatalf("фильм: %+v", pg)
	}
	if !slices.Equal(pg.EpisodeNums, []int{1}) || pg.EpisodeSecs[1] != 6396 {
		t.Fatalf("серии %v, длина %v", pg.EpisodeNums, pg.EpisodeSecs)
	}
	// Фильм — одна серия, какой бы номер ни спросили; Aksor не разбираем.
	for _, ep := range []int{0, 1} {
		pls := yummyPlayers(yummyItem{pg: pg, videos: a.Videos}, ep)
		if !strings.HasPrefix(pls.Kodik, "https://kodikplayer.com/video/25135/") || pls.Alloha == "" || pls.CVHPub == "" {
			t.Fatalf("серия %d: %+v", ep, pls)
		}
	}

	p := newYummy(nil, "")
	ti := p.toTitle(pg)
	if ti.Kind != "movie" || ti.Kinopoisk != "958722" || ti.Title != "Твоё имя / Kimi no Na wa." || ti.Genres[0] != "Аниме" {
		t.Fatalf("тайтл: %+v", ti)
	}

	// Серия фильма — с точной длиной, без пометки «оценка».
	p.eng.(*yummy).items.Put(pg.ID, yummyItem{pg: pg, videos: a.Videos})
	eps, err := p.Episodes(context.Background(), kernel.ProviderRef{ProviderID: YummyID, ItemID: pg.ID})
	if err != nil || len(eps) != 1 || eps[0].DurationSec != 6396 || eps[0].DurationApprox {
		t.Fatalf("серии фильма: %+v %v", eps, err)
	}
}

func TestYummy_SeriesEpisodes(t *testing.T) {
	a := yummyFixture(t, "yummy_anime_23369.json")
	p := newYummy(nil, "")
	p.eng.(*yummy).items.Put("23369", yummyItem{pg: yummyPage(a), videos: a.Videos})
	ref := kernel.ProviderRef{ProviderID: YummyID, ItemID: "23369"}
	eps, err := p.Episodes(context.Background(), ref)
	if err != nil || len(eps) != 2 || eps[0].EpisodeNo != 1 || eps[0].SeasonNo != 1 || eps[1].DurationSec != 1424 || eps[1].DurationApprox {
		t.Fatalf("серии: %+v %v", eps, err)
	}
	ti, err := p.Title(context.Background(), ref)
	if err != nil || ti.Kind != "series" || ti.SeasonNo != 1 || ti.MAL != "59853" {
		t.Fatalf("тайтл: %+v %v", ti, err)
	}
}

func TestYummy_List(t *testing.T) {
	var r struct {
		Response []yummyAnime `json:"response"`
	}
	if err := json.Unmarshal([]byte(load(t, "yummy_list.json")), &r); err != nil || len(r.Response) != 5 {
		t.Fatalf("список: %d %v", len(r.Response), err)
	}
	short, movie, tv := yummyPage(r.Response[0]), yummyPage(r.Response[1]), yummyPage(r.Response[2])
	if !short.Movie || !movie.Movie || tv.Movie {
		t.Fatalf("вид: короткий %v, фильм %v, сериал %v", short.Movie, movie.Movie, tv.Movie)
	}
	// В списке нет видео: серий не знаем, их даст страница тайтла.
	if movie.MAL != "1689" || movie.KP != "280961" || movie.Year != 2007 || len(movie.EpisodeNums) != 0 || movie.Poster == "" {
		t.Fatalf("фильм из списка: %+v", movie)
	}
	// «A3! Осень и зима» и «A3! Весна и лето» — разные сезоны с общим
	// номером Кинопоиска: склеивать сезоны можно только по MAL.
	a3, a3b := yummyPage(r.Response[3]), yummyPage(r.Response[4])
	if a3.KP != a3b.KP || a3.MAL == a3b.MAL {
		t.Fatalf("сезоны A3!: %+v / %+v", a3, a3b)
	}
	// Поэтому у сериала Кинопоиск в тайтл не идёт, у фильма — идёт.
	p := newYummy(nil, "")
	if ti := p.toTitle(a3); ti.Kinopoisk != "" || ti.MAL != "40272" {
		t.Fatalf("сериал с Кинопоиском франшизы: %+v", ti)
	}
	if ti := p.toTitle(movie); ti.Kinopoisk != "280961" {
		t.Fatalf("фильм без Кинопоиска: %+v", ti)
	}

	// Поиск отвечает той же формой, лучшие первыми.
	if err := json.Unmarshal([]byte(load(t, "yummy_search.json")), &r); err != nil || len(r.Response) == 0 {
		t.Fatalf("поиск: %v", err)
	}
	if first := yummyPage(r.Response[0]); first.Title != "Твоё имя" || !first.Movie || first.MAL != "32281" {
		t.Fatalf("поиск «твоё имя»: %+v", first)
	}
}

func TestYummy_Feed(t *testing.T) {
	var f yummyFeed
	if err := json.Unmarshal([]byte(load(t, "yummy_feed.json")), &f); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 15, 18, 40, 0, 0, time.UTC)
	got := parseYummyFeed(f, now)
	// 20 последних видео + онгоинги с серией за две недели; анонсы
	// (вышло 0) — нет.
	var sched []string
	for _, l := range got[20:] {
		sched = append(sched, l.ID)
	}
	if len(got) < 20 || got[0].ID != "27233" || got[0].Marker != "v1374016" {
		t.Fatalf("видео: %+v", got[:min(3, len(got))])
	}
	want := []string{"27233", "30778", "30737", "30050", "26452", "27105", "25530"}
	if !slices.Equal(sched, want) {
		t.Fatalf("расписание %v, ждали %v", sched, want)
	}
	// Через месяц те же онгоинги свежими не считаются.
	if late := parseYummyFeed(f, now.Add(30*24*time.Hour)); len(late) != 20 {
		t.Fatalf("через месяц: %d", len(late))
	}

	// Тайтл и в видео, и в расписании — один раз.
	var m markers
	if first := m.changed(got); len(first) != 20 {
		t.Fatalf("первый проход: %d", len(first))
	}
	if again := m.changed(got); len(again) != 0 {
		t.Fatalf("повторный проход: %v", again)
	}
}

func TestYummy_Latin(t *testing.T) {
	for s, want := range map[string]bool{
		"Kimi no Na wa.": true, "Your Name.": true, "A3! Season Autumn & Winter": true,
		"君の名は": false, "Твоё имя": false, "DARK MOON　-黒の月-": false, "2025": false,
	} {
		if latin(s) != want {
			t.Errorf("latin(%q) = %v", s, !want)
		}
	}
}
