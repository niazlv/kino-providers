package jutsu

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/niazleushkin/kino/providers/embeds"
)

func load(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestXFP_Series(t *testing.T) {
	p, slots, ok := parseXFPPage(load(t, "xfp_net_9031.html"), "https://jut-su.net")
	if !ok || slots != 2 {
		t.Fatalf("страница: ok=%v слотов=%d", ok, slots)
	}
	if p.ID != "9031" || p.Title != "Великий правитель (2023)" || p.Season != 2 || p.Original != "Da Zhuzai: Nian Fan 2" {
		t.Fatalf("заголовок: %+v", p)
	}
	if p.Movie || p.Aired != 36 || p.Year != 2026 || p.Minutes != 22 || p.Finished || len(p.Genres) != 6 {
		t.Fatalf("поля: %+v", p)
	}
	if p.Poster != "https://jut-su.net/static/posters/350x450/velikij-pravitel-2023-2-sezon.webp" || p.Plot == "" {
		t.Fatalf("постер %q, описание %d", p.Poster, len(p.Plot))
	}
	// Карточки «похожих» ниже плеера в поля тайтла не попадают.
	if strings.Contains(p.Plot, "Смотрите похожее") {
		t.Fatal("в описание попал блок похожих")
	}
}

func TestXFP_MovieAndOtherSite(t *testing.T) {
	m, _, _ := parseXFPPage(load(t, "xfp_net_16_movie.html"), "https://jut-su.net")
	if !m.Movie || m.Title != "Клинок, рассекающий демонов: Бесконечный поезд. Фильм" || m.Minutes != 116 || m.Year != 2020 || !m.Finished {
		t.Fatalf("фильм: %+v", m)
	}
	// У jutsu.tv другая вёрстка, но те же поля: «Год» вместо статуса с
	// годом, подпись серий на постере.
	tv, slots, ok := parseXFPPage(load(t, "xfp_tv_5432.html"), "https://jutsu.tv")
	if !ok || slots != 2 || tv.ID != "5432" || tv.Title != "Чёрный клевер" || tv.Season != 2 || tv.Original != "Black Clover 2nd Season" {
		t.Fatalf("jutsu.tv: %+v слотов=%d", tv, slots)
	}
	if tv.Year != 2026 || tv.Aired != 1 || tv.Movie || !strings.HasPrefix(tv.Poster, "https://jutsu.tv/static/posters/") {
		t.Fatalf("jutsu.tv поля: %+v", tv)
	}
}

func TestXFP_Slots(t *testing.T) {
	var pg titlePage
	trailers := 0
	applySlot(&pg, []byte(load(t, "xfp_slot_cvh.json")), &trailers)
	applySlot(&pg, []byte(load(t, "xfp_slot_kodik.json")), &trailers)
	applySlot(&pg, []byte(load(t, "xfp_slot_parlorate.json")), &trailers)
	if pg.MAL != "61556" || pg.CVHPub != "903" || pg.Kodik != "https://kodikplayer.com/serial/72655/d0060c4ee1ed761f813f24fe02a06d36/720p" || pg.Movie {
		t.Fatalf("плееры: %+v", pg)
	}
	if trailers != 0 {
		t.Fatalf("чужой плеер посчитан трейлером: %d", trailers)
	}
	// Одиночное видео у Kodik — фильм, только если это видно и по
	// названию: ONA и спешлы в одну серию у других площадок — сериалы.
	movie := titlePage{Title: "Клинок, рассекающий демонов: Бесконечный поезд. Фильм"}
	applySlot(&movie, []byte(load(t, "xfp_slot_kodik_movie.json")), &trailers)
	if !movie.Movie {
		t.Fatal("одиночное видео с «Фильм» в названии — фильм")
	}
	ona := titlePage{Title: "Великий притворщик: Разблюто", Original: "Great Pretender: Razbliuto"}
	applySlot(&ona, []byte(load(t, "xfp_slot_kodik_movie.json")), &trailers)
	if ona.Movie {
		t.Fatal("ONA одним видео принята за фильм")
	}
	// Зарубежному адресу во всех слотах — трейлер.
	var hidden titlePage
	n := 0
	applySlot(&hidden, []byte(load(t, "xfp_slot_trailer.json")), &n)
	applySlot(&hidden, []byte(load(t, "xfp_slot_trailer.json")), &n)
	if n != 2 || hidden.MAL != "" || hidden.Kodik != "" {
		t.Fatalf("трейлеры: %d %+v", n, hidden)
	}
}

func TestXFP_Lists(t *testing.T) {
	cards := parseXFPCards(load(t, "xfp_net_anime.html"))
	if len(cards) != 20 || cards[0] != (listed{ID: "5999", Marker: "48 серий"}) {
		t.Fatalf("каталог: %d %+v", len(cards), cards[:min(len(cards), 2)])
	}
	tv := parseXFPCards(load(t, "xfp_tv_home.html"))
	if len(tv) < 10 || tv[0].ID == "" || !strings.Contains(tv[0].Marker, "сери") {
		t.Fatalf("главная jutsu.tv: %d %+v", len(tv), tv[:min(len(tv), 2)])
	}
	found := parseXFPCards(load(t, "xfp_net_search.html"))
	if len(found) == 0 || found[0].ID != "2346" {
		t.Fatalf("поиск: %+v", found)
	}
	if m := xfpMapRe.FindStringSubmatch(load(t, "xfp_net_sitemap.xml")); m == nil || m[1] != "https://jut-su.net/uploads/anime_pages.xml" {
		t.Fatalf("карта сайта: %v", m)
	}
	if ids := parseLocIDs(load(t, "xfp_net_anime_pages.xml")); len(ids) != 3 || ids[0] != "9367" {
		t.Fatalf("список тайтлов: %v", ids)
	}
}

func TestJ10_Release(t *testing.T) {
	const id = "shingeki-no-kyojin-16498/shingeki-no-kyojin-season-2-25777"
	p, more, ok := parseJ10Release(load(t, "j10_release_25777.html"), id)
	if !ok || more {
		t.Fatalf("страница: ok=%v ещё=%v", ok, more)
	}
	if p.MAL != "25777" || p.Title != "Атака титанов" || p.Season != 2 || p.Year != 2017 || p.Movie {
		t.Fatalf("заголовок: %+v", p)
	}
	if p.Original != "Shingeki no Kyojin Season 2" || len(p.Genres) != 7 || p.Plot == "" || p.Poster == "" {
		t.Fatalf("поля: %+v", p)
	}
	if len(p.EpisodeNums) != 12 || p.EpisodeNums[0] != 1 || p.EpisodeNums[11] != 12 {
		t.Fatalf("серии: %v", p.EpisodeNums)
	}

	f, _, ok := parseJ10Release(load(t, "j10_film_23775.html"), "shingeki-no-kyojin-16498/shingeki-no-kyojin-movie-1-guren-no-yumiya-23775")
	if !ok || !f.Movie || f.Title != "Атака титанов: Багровые луки и стрелы" || f.Year != 2014 || f.MAL != "23775" {
		t.Fatalf("фильм: %+v", f)
	}
	if _, _, ok := parseJ10Release(load(t, "j10_film_23775.html"), "x-1/y-2"); ok {
		t.Fatal("чужой номер MAL разобран как фильм")
	}
}

func TestJ10_Franchise(t *testing.T) {
	rel := parseJ10Franchise(load(t, "j10_franchise_16498.html"))
	var seasons, films []titlePage
	for _, r := range rel {
		if r.Movie {
			films = append(films, r)
		} else {
			seasons = append(seasons, r)
		}
	}
	if len(seasons) != 8 || len(films) != 5 {
		t.Fatalf("сезонов %d, фильмов %d", len(seasons), len(films))
	}
	s1 := seasons[0]
	if s1.ID != "shingeki-no-kyojin-16498/shingeki-no-kyojin-16498" || s1.MAL != "16498" || s1.Season != 1 || s1.Year != 2013 || len(s1.EpisodeNums) != 25 {
		t.Fatalf("первый сезон: %+v", s1)
	}
	// «3 сезон, часть 2» — третий сезон, «часть» сезоном не считается.
	if p := seasons[3]; p.MAL != "38524" || p.Season != 3 || p.Title != "Атака титанов" {
		t.Fatalf("часть сезона: %+v", p)
	}
	if f := films[0]; f.MAL != "23775" || f.Title != "Атака титанов: Багровые луки и стрелы" ||
		f.ID != "shingeki-no-kyojin-16498/shingeki-no-kyojin-movie-1-guren-no-yumiya-23775" {
		t.Fatalf("фильм: %+v", f)
	}

	op := parseJ10Franchise(load(t, "j10_franchise_21.html"))
	if len(op) == 0 || op[0].MAL != "21" || op[0].EpisodeNums != nil {
		t.Fatalf("Ван-Пис: больше сотни серий — список даст страница выпуска: %+v", op[:min(len(op), 1)])
	}
	for _, r := range op {
		if r.MAL == "57557" {
			t.Fatal("анонс без серий попал в каталог")
		}
	}
}

func TestJ10_Players(t *testing.T) {
	u, err := parseJ10Player([]byte(load(t, "j10_player_alloha.json")), "alloha")
	if err != nil || !strings.HasPrefix(u, "https://alibi.stravers.live/?token_movie=") {
		t.Fatalf("alloha: %q %v", u, err)
	}
	s, e, serial := allohaEpisode(u, embeds.AllohaPlayer{Kind: "serial"})
	if s != 1 || e != 25 || !serial {
		t.Fatalf("серия балансера: %d %d %v", s, e, serial)
	}
	if _, _, serial := allohaEpisode(u, embeds.AllohaPlayer{Kind: "movie"}); serial {
		t.Fatal("фильм принят за сериал")
	}
	if k, err := parseJ10Player([]byte(load(t, "j10_player_kodik.json")), "kodik"); err != nil || !strings.Contains(k, "kodikplayer.com/seria/") {
		t.Fatalf("kodik: %q %v", k, err)
	}
	if !begetStub(load(t, "j10_beget_stub.html")) || begetStub(load(t, "j10_player_kodik.json")) {
		t.Fatal("заглушка защиты хостинга не узнана")
	}
	if fr := parseJ10Franchises(load(t, "j10_sitemap_titles.xml")); len(fr) != 3 || fr[0] != "https://jutsu-anime.ru/anime/cowboy-bebop-1/" {
		t.Fatalf("карта франшиз: %v", fr)
	}
}

func TestDLE_Page(t *testing.T) {
	p, ok := parseDLEPage(load(t, "dle_8223.html"))
	if !ok || p.ID != "8223" || p.Title != "Монолог фармацевта" || p.Season != 3 || p.Original != "Kusuriya no Hitorigoto 3rd Season" {
		t.Fatalf("заголовок: %+v", p)
	}
	if !slices.Equal(p.AltTitles, []string{"The Pharmacist's Monologue", "Drugstore Soliloquy"}) || p.Year != 2026 || len(p.Genres) != 2 || p.Finished || p.Movie {
		t.Fatalf("поля: %+v", p)
	}
	if p.Kodik != "https://kodikplayer.com/serial/78386/85f4d18a111da5e4e609c1d67d6a8e9c/720p" || p.Poster == "" {
		t.Fatalf("плеер %q постер %q", p.Kodik, p.Poster)
	}
	if p.Plot == "" || strings.Contains(p.Plot, "Части аниме") {
		t.Fatalf("описание: %q", p.Plot)
	}
}

func TestDLE_Lists(t *testing.T) {
	cards := parseDLECards(load(t, "dle_home.html"))
	if len(cards) < 10 || cards[0] != (listed{ID: "8168", Marker: "ТВ-сериал, 2026 Серий: 12"}) {
		t.Fatalf("главная: %d %+v", len(cards), cards[:min(len(cards), 1)])
	}
}

func TestSplitSeason(t *testing.T) {
	for in, want := range map[string]struct {
		name   string
		season int
	}{
		"Монолог фармацевта (3 сезон)": {"Монолог фармацевта", 3},
		"Агент времени, Сезон 3":       {"Агент времени", 3},
		"Чёрный клевер 2 сезон":        {"Чёрный клевер", 2},
		"Гинтама 3":                    {"Гинтама 3", 0},
	} {
		n, s := splitSeason(in)
		if n != want.name || s != want.season {
			t.Errorf("%q -> %q %d", in, n, s)
		}
	}
	if n, s := j10SeasonName("Атака титанов 4 сезон (Финал), часть 1"); n != "Атака титанов" || s != 4 {
		t.Errorf("j10: %q %d", n, s)
	}
}

func TestMarkers(t *testing.T) {
	var m markers
	first := m.changed([]listed{{ID: "1", Marker: "1 серия"}, {ID: "2", Marker: "5 серий"}, {ID: "1", Marker: "1 серия"}})
	if !slices.Equal(first, []string{"1", "2"}) {
		t.Fatalf("первый проход: %v", first)
	}
	next := m.changed([]listed{{ID: "1", Marker: "2 серии"}, {ID: "2", Marker: "5 серий"}})
	if !slices.Equal(next, []string{"1"}) {
		t.Fatalf("вышла серия только у первого: %v", next)
	}
}

func TestAllohaOptions_Order(t *testing.T) {
	files := map[string]embeds.AllohaFile{
		"alloha:66":  {TranslationID: "66", Translation: "Дублированный"},
		"alloha:10":  {TranslationID: "10", Translation: "Anilibria"},
		"alloha:231": {TranslationID: "231", Translation: "Казахский"},
		"alloha:79":  {TranslationID: "79", Translation: "Субтитры"},
	}
	var got []string
	for _, o := range embeds.Order(allohaOptions(files, embeds.AllohaFile{TranslationID: "66"}), "", "") {
		got = append(got, o.Title)
	}
	// Озвучка плеера по умолчанию — первой, русские — следом, чужие языки и
	// субтитры — в конце.
	if !slices.Equal(got, []string{"Дублированный", "Anilibria", "Казахский", "Субтитры"}) {
		t.Fatalf("порядок: %v", got)
	}
}

func TestCovers_SeriaIframe(t *testing.T) {
	// iframe одной серии (j10): выбранная озвучка её играет, даже если
	// списка серий на странице нет.
	kp := embeds.KodikPage{VType: "seria"}
	if !covers(embeds.KodikTranslation{Selected: true}, 25, kp) {
		t.Fatal("выбранная озвучка на странице серии")
	}
	if covers(embeds.KodikTranslation{EpisodeCount: "12"}, 25, kp) {
		t.Fatal("у озвучки 12 серий, 25-й нет")
	}
	// Одиночное видео: счётчик серий «0», а серия одна — первая.
	single := embeds.KodikPage{VType: "video"}
	if !covers(embeds.KodikTranslation{EpisodeCount: "0"}, 1, single) || covers(embeds.KodikTranslation{}, 2, single) {
		t.Fatal("озвучки одиночного видео играют только серию 1")
	}
}
