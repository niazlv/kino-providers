package lordfilm

import (
	"os"
	"reflect"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseSitePage(t *testing.T) {
	p, ok := parseSitePage(fixture(t, "testdata/season_page.html"))
	if !ok {
		t.Fatal("страница не разобрана")
	}
	if p.URL != "https://www.lordtvserials.ru/jeta-chertova-ljubov-sezon-1" ||
		p.Title != "Эта чёртова любовь, Сезон 1 (2026)" ||
		p.TokenMovie != "0600081315f3d4d1d6198b8481074f" || p.Token != "fixturealloha00000000000000000" || p.Other {
		t.Fatalf("страница: %+v", p)
	}

	// На части страниц вместо балансера — Kodik: тайтл есть, плеера нашего нет.
	k, ok := parseSitePage(fixture(t, "testdata/season_page_kodik.html"))
	if !ok || k.TokenMovie != "" || !k.Other {
		t.Fatalf("страница с Kodik: %+v", k)
	}

	if _, ok := parseSitePage("<html><body>404</body></html>"); ok {
		t.Fatal("пустая страница разобрана")
	}
}

func TestParseSitemap(t *testing.T) {
	got := parseSitemap(fixture(t, "testdata/sitemap.xml"))
	want := []string{
		"https://www.lordtvserials.ru/ozark-sezon-1-hd",
		"https://www.lordtvserials.ru/ozark-sezon-2-hd",
		"https://www.lordtvserials.ru/v-luchshem-mire-sezno-2",
		"https://www.lordtvserials.ru/2099-season",
		"https://www.lordtvserials.ru/bezdna-sezon-1-2026",
		"https://www.lordtvserials.ru/bezdna-sezon-1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("карта сайта:\n%q\nждали\n%q", got, want)
	}
}

func TestShowKey(t *testing.T) {
	cases := map[string]string{
		"https://www.lordtvserials.ru/ozark-sezon-1-hd":              "ozark-hd",
		"https://www.lordtvserials.ru/ozark-sezon-4-hd":              "ozark-hd",
		"https://www.lordtvserials.ru/v-luchshem-mire-sezno-2":       "v-luchshem-mire",
		"https://www.lordtvserials.ru/2099-season":                   "2099",
		"https://www.lordtvserials.ru/bezdna-sezon-1-2026":           "bezdna-2026",
		"https://www.lordtvserials.ru/bezdna-sezon-1":                "bezdna",
		"https://www.lordtvserials.ru/jeta-chertova-ljubov-sezon-1":  "jeta-chertova-ljubov",
		"https://www.lordtvserials.ru/jeta-chertova-ljubov-sezon-12": "jeta-chertova-ljubov",
	}
	for in, want := range cases {
		if got := showKey(in); got != want {
			t.Errorf("%s: %q, ждали %q", in, got, want)
		}
	}
}

func TestParseListing(t *testing.T) {
	got := parseListing(fixture(t, "testdata/home.html"))
	if len(got) != 4 {
		t.Fatalf("карточек %d: %+v", len(got), got)
	}
	if got[0].URL != "https://www.lordtvserials.ru/gorod-krovi-sezon-1" || got[0].Marker != "1 сезон все серии" {
		t.Fatalf("первая: %+v", got[0])
	}
	if got[1].Marker != "1 сезон 1 серия" {
		t.Fatalf("вторая: %+v", got[1])
	}
}
