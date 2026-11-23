package animegome

import (
	"encoding/json"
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

func content(t *testing.T, name string) string {
	var r struct {
		Data struct {
			Content string `json:"content"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(load(t, name)), &r); err != nil {
		t.Fatal(err)
	}
	return r.Data.Content
}

func TestParseTitlePage(t *testing.T) {
	p, ok := parseTitlePage("princessa-shpionka-421", load(t, "title_421.html"))
	if !ok {
		t.Fatal("не разобрана")
	}
	if p.ID != "421" || p.Title != "Принцесса-шпионка" || p.Original != "Princess Principal" || p.Year != 2017 {
		t.Fatalf("заголовок: %+v", p)
	}
	if p.Movie || p.seasonNo() != 1 || p.Episodes != 12 || p.Status != "Вышел" || len(p.Genres) != 2 || p.Poster == "" {
		t.Fatalf("поля: %+v", p)
	}

	m, _ := parseTitlePage("princessa-shpionka-ukrotitel-korony-2309", load(t, "title_2309_movie.html"))
	// У фильма в JSON-LD нет даты — год берётся из «Выпуск».
	if !m.Movie || m.seasonNo() != 0 || m.Year != 2021 || m.Minutes != 53 {
		t.Fatalf("фильм: %+v", m)
	}

	op, _ := parseTitlePage("van-pis-s1-65", load(t, "title_65.html"))
	if op.Status != "Онгоинг" || len(op.AltTitles) != 1 || op.AltTitles[0] != "Большой куш" || op.Year != 1999 {
		t.Fatalf("онгоинг: %+v", op)
	}
}

func TestParsePlayer(t *testing.T) {
	c := content(t, "player_421.json")
	eps, total := parseEpisodes(c)
	if total != 12 || len(eps) != 12 || eps[0].Number != 1 || eps[0].ID != "7354" {
		t.Fatalf("серии: %d из %d, %+v", len(eps), total, eps[:1])
	}
	em := parseEmbeds(c)
	if len(em) == 0 || malOf(em) != "35240" {
		t.Fatalf("плееры: %d, mal=%s", len(em), malOf(em))
	}

	movie := content(t, "player_2309_movie.json")
	if eps, _ := parseEpisodes(movie); len(eps) != 0 {
		t.Fatalf("у фильма не должно быть списка серий: %v", eps)
	}
	var aniboom bool
	for _, e := range parseEmbeds(movie) {
		if e.ProviderID == "24" && e.Dubbing == "AniLibria" && e.Translation == "2" {
			aniboom = true
		}
	}
	if !aniboom {
		t.Fatalf("кнопка AniBoom не разобрана: %+v", parseEmbeds(movie))
	}

	ep := content(t, "videos_ep10.json")
	var kinds = map[string]bool{}
	for _, e := range parseEmbeds(ep) {
		kinds[e.Provider] = true
	}
	if !kinds["CVH"] || !kinds["Kodik"] || !kinds["Sibnet"] {
		t.Fatalf("плееры серии: %v", kinds)
	}
}

func TestParseSitemapAndSearch(t *testing.T) {
	es := parseSitemap(load(t, "sitemap.xml"))
	if len(es) != 5 || idOf(es[0].Slug) != "11" || es[0].Lastmod.IsZero() {
		t.Fatalf("карта сайта: %+v", es)
	}
	var hits []string
	for _, m := range animeURLRe.FindAllStringSubmatch(content(t, "search.json"), -1) {
		hits = append(hits, m[1])
	}
	if len(hits) == 0 || hits[0] != "van-pis-s1-65" {
		t.Fatalf("поиск: %v", hits)
	}
	if videoPlayerAttrs(load(t, "cvh_iframe.html"))["data-publisher-id"] != "747" {
		t.Fatal("атрибуты плеера CVH на нескольких строках не разобраны")
	}
}
