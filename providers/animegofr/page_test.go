package animegofr

import (
	"os"
	"testing"
)

func load(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseTitlePage_Series(t *testing.T) {
	p, ok := parseTitlePage(load(t, "title_1876.html"))
	if !ok {
		t.Fatal("страница не разобрана")
	}
	if p.ID != "1876" || p.Title != "Принцесса-медуза" || p.Season != 1 || p.Original != "Kuragehime" {
		t.Fatalf("заголовок: %+v", p)
	}
	if p.Kind != "ТВ-сериал" || p.Aired != 11 || p.Year != 2010 || p.Minutes != 22 || p.Status != "Завершён" {
		t.Fatalf("поля: %+v", p)
	}
	if p.MAL != "8129" || p.CVHPub != "2179" || p.KodikIframe == "" {
		t.Fatalf("плееры: mal=%s pub=%s kodik=%s", p.MAL, p.CVHPub, p.KodikIframe)
	}
	if p.Poster != "https://animego.fr/uploads/posts/2024-06/princessa-meduza.webp" || len(p.Genres) != 1 || p.Plot == "" {
		t.Fatalf("постер %q, жанры %v", p.Poster, p.Genres)
	}
	if p.movie() || p.seasonNo() != 1 {
		t.Fatal("сериал принят за фильм")
	}
}

func TestParseTitlePage_MovieAndSeasons(t *testing.T) {
	m, _ := parseTitlePage(load(t, "title_737_movie.html"))
	// «Девушки и танки. Фильм 1 сезон»: маркер сезона у фильма площадка
	// ставит тоже, но сезоном фильм это не делает.
	if !m.movie() || m.seasonNo() != 0 || m.Title != "Девушки и танки. Фильм" || m.Minutes != 120 {
		t.Fatalf("фильм: %+v", m)
	}
	if m.Original != "Girls & Panzer Movie" {
		t.Fatalf("сущности в оригинальном названии: %q", m.Original)
	}
	s2, _ := parseTitlePage(load(t, "title_2520_season2.html"))
	if s2.seasonNo() != 2 || s2.Title != "Пожиратель звёзд" || len(s2.AltTitles) != 3 || s2.MAL != "49571" {
		t.Fatalf("второй сезон: %+v", s2)
	}
	one, _ := parseTitlePage(load(t, "title_653_ongoing.html"))
	if one.Status != "Онгоинг" || one.Aired != 1178 || one.Year != 1999 {
		t.Fatalf("онгоинг: %+v", one)
	}
}

func TestParseLists(t *testing.T) {
	upd := parseUpdates(load(t, "home_updates.html"))
	if len(upd) < 2 || upd[0].URL != "https://animego.fr/6595-kontinent-sily-i-duha.html" || upd[0].Marker != "1 сезон 215 серия" {
		t.Fatalf("обновления: %+v", upd)
	}
	cards := parseCards(load(t, "search.html"))
	if len(cards) != 3 || idOf(cards[0].URL) != "653" {
		t.Fatalf("карточки: %+v", cards)
	}
	if urls := parseSitemap(load(t, "sitemap_news.xml")); len(urls) != 4 {
		t.Fatalf("карта сайта: %v", urls)
	}
}
