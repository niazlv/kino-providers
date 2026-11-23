package embeds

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
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Страница iframe Kodik снята с живого One Piece (сокращена): озвучки,
// сезоны со спешлами и серии, часть которых добита другой озвучкой.
func TestParseKodikPage(t *testing.T) {
	p, err := ParseKodikPage(string(fixture(t, "kodik_serial.html")))
	if err != nil {
		t.Fatal(err)
	}
	if p.Params["d"] != "animego.fr" || p.Params["d_sign"] == "" || p.VType != "seria" || p.VID == "" {
		t.Fatalf("параметры: %+v %s %s", p.Params, p.VType, p.VID)
	}
	if !strings.HasPrefix(p.JS, "/assets/js/app.serial.") {
		t.Fatalf("скрипт плеера не найден: %q", p.JS)
	}
	if len(p.Translations) != 3 || p.Translations[0].Title != "Shachiburi" || !p.Translations[0].Selected {
		t.Fatalf("озвучки: %+v", p.Translations)
	}
	if tr := p.Translations[1]; tr.Title != "Макс Летов & ShiYori" || tr.MediaType != "serial" || tr.MediaHash == "" {
		t.Fatalf("сущности в подписи не раскодированы: %+v", tr)
	}
	var special, first int
	for _, e := range p.Episodes {
		switch e.Season {
		case 0:
			special++
		case 1:
			first++
			if e.Number == 1 && (!e.Other || e.OtherTitle != "Субтитры") {
				t.Fatalf("подменённая серия не помечена: %+v", e)
			}
		}
	}
	// «1022.5 серия» — дробная, в список не попадает.
	if special != 0 || first != 3 {
		t.Fatalf("серии: спешлов %d, первого сезона %d — %+v", special, first, p.Episodes)
	}
}

func TestParseKodikPage_SingleTranslation(t *testing.T) {
	// Одиночное видео с одной озвучкой: переключателя нет, озвучка — в
	// переменных страницы.
	p, err := ParseKodikPage(string(fixture(t, "kodik_video_single.html")))
	if err != nil {
		t.Fatal(err)
	}
	if p.VType != "video" || p.VID != "101152" {
		t.Fatalf("видео: %s %s", p.VType, p.VID)
	}
	if len(p.Translations) != 1 {
		t.Fatalf("озвучки: %+v", p.Translations)
	}
	tr := p.Translations[0]
	if tr.ID != "3266" || tr.Title != "Panzu.info" || !tr.Selected || tr.MediaType != "video" || tr.MediaID != "101152" || tr.MediaHash != p.VHash {
		t.Fatalf("озвучка: %+v", tr)
	}
	// Страница со списком озвучек берёт их из списка, а не из переменных.
	s, _ := ParseKodikPage(string(fixture(t, "kodik_serial.html")))
	if len(s.Translations) != 3 {
		t.Fatalf("список озвучек сериала: %d", len(s.Translations))
	}
}

func TestParseKodikPage_GeoBlock(t *testing.T) {
	_, err := ParseKodikPage(string(fixture(t, "kodik_geoblock.html")))
	if !errors.Is(err, ErrGeoBlocked) || !errors.Is(err, kernel.ErrUnavailable) {
		t.Fatalf("блокировка по стране не распознана: %v", err)
	}
}

func TestKodikLinks_DecodeAndPickHeight(t *testing.T) {
	now := time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)
	s, err := parseKodikLinks(fixture(t, "kodik_links.json"), 480, now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.URL, "https://cloud.solodcdn.com/") || !strings.Contains(s.URL, "/480.mp4:hls:manifest.m3u8") {
		t.Fatalf("ссылка: %s", s.URL)
	}
	if len(s.AllowedOrigins) != 1 || s.AllowedOrigins[0] != "solodcdn.com" {
		t.Fatalf("origins: %v", s.AllowedOrigins)
	}
	if len(s.Heights) != 3 || s.ExpiresAt.After(now.Add(6*time.Hour)) || !s.ExpiresAt.After(now) {
		t.Fatalf("качества %v, срок %v", s.Heights, s.ExpiresAt)
	}
	best, _ := parseKodikLinks(fixture(t, "kodik_links.json"), 0, now)
	if !strings.Contains(best.URL, "/720.mp4") {
		t.Fatalf("без ограничения ожидалось лучшее качество: %s", best.URL)
	}
}

func TestDecodeKodikSrc_AnyShift(t *testing.T) {
	const plain = "//cloud.example/useruploads/x/720.mp4:hls:manifest.m3u8"
	enc := "Ly9jbG91ZC5leGFtcGxlL3VzZXJ1cGxvYWRzL3gvNzIwLm1wNDpobHM6bWFuaWZlc3QubTN1OA"
	for _, shift := range []int{8, 13} { // обратный сдвиг к 18 и к старому ROT13
		got, err := DecodeKodikSrc(caesar(enc, 26-shift))
		if err != nil || got != plain {
			t.Fatalf("сдвиг %d: %q %v", shift, got, err)
		}
	}
}

func TestParseCVH(t *testing.T) {
	pl, err := ParseCVHPlaylist(fixture(t, "cvh_playlist_serial.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !pl.IsSerial || len(pl.Items) != 11 || pl.Items[0].Episode != 1 || pl.Items[0].Voice() != "AniDUB" {
		t.Fatalf("сериал: %+v", pl)
	}
	movie, err := ParseCVHPlaylist(fixture(t, "cvh_playlist_movie.json"))
	if err != nil || movie.IsSerial || len(movie.Items) == 0 || movie.Items[0].Episode != 0 {
		t.Fatalf("фильм: %+v %v", movie, err)
	}

	v, err := ParseCVHVideo(fixture(t, "cvh_video.json"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if v.Duration != 1371 || !strings.Contains(v.Stream.URL, "okcdn.ru/video.m3u8") {
		t.Fatalf("видео: %+v", v)
	}
	if v.Stream.Headers["User-Agent"] != UserAgent {
		t.Fatal("ссылка подписана под семейство браузера — UA обязан ехать в тикет")
	}
	if v.Stream.AllowedOrigins[0] != "okcdn.ru" || v.Stream.ExpiresAt.Year() != 2026 {
		t.Fatalf("origins %v, срок %v", v.Stream.AllowedOrigins, v.Stream.ExpiresAt)
	}
}

func TestParseAniBoom(t *testing.T) {
	s, dur, err := ParseAniBoom(string(fixture(t, "aniboom_embed.html")), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(s.URL, "/master.m3u8") || dur != 1430 {
		t.Fatalf("поток %s, длительность %d", s.URL, dur)
	}
	if s.Headers["Referer"] != "https://aniboom.one/" || s.AllowedOrigins[0] != "ya-low1.site" {
		t.Fatalf("заголовки %v, origins %v", s.Headers, s.AllowedOrigins)
	}
}

func TestOrder(t *testing.T) {
	opts := []Option{
		{ID: "kodik:1", Title: "AniDUB", Player: "Kodik", Rank: 3},
		{ID: "cvh:Субтитры", Title: "Субтитры", Player: "CVH", Rank: 1},
		{ID: "cvh:AnilibriaTV", Title: "AnilibriaTV", Player: "CVH", Rank: 1},
		{ID: "kodik:2", Title: "AniLibria", Player: "Kodik", Rank: 3},
	}
	ids := func(os []Option) string {
		var s []string
		for _, o := range os {
			s = append(s, o.ID)
		}
		return strings.Join(s, ",")
	}
	if got := ids(Order(opts, "", "")); got != "cvh:AnilibriaTV,kodik:1,kodik:2,cvh:Субтитры" {
		t.Fatalf("по умолчанию: %s", got)
	}
	if got := ids(Order(opts, "", "AniLibria")); got != "cvh:AnilibriaTV,kodik:2,kodik:1,cvh:Субтитры" {
		t.Fatalf("по студии: %s", got)
	}
	if got := ids(Order(opts, "kodik:1", "AniLibria")); got != "kodik:1" {
		t.Fatalf("явный выбор: %s", got)
	}
	if got := Order(opts, "nope", ""); got != nil {
		t.Fatalf("незнакомый номер должен давать пусто: %v", got)
	}
}

// Кадр берётся у видео с озвучкой; видео с субтитрами — лишь запасное.
func TestCVHThumbnail_PrefersVoiceOver(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		_, _ = w.Write([]byte(`{"duration":1,"thumbUrl":"https://iv.okcdn.ru/p?id=` + r.URL.Path[len("/video/"):] +
			`","sources":{"hlsUrl":"https://vd1.okcdn.ru/video.m3u8?expires=1789637289649"}}`))
	}))
	defer srv.Close()
	c := NewCVH(NewClient(srv.Client(), 0))
	c.base = srv.URL
	pl := CVHPlaylist{IsSerial: true, Items: []CVHItem{
		{VKID: "10", VoiceType: "Субтитры", Episode: 3},
		{VKID: "11", VoiceStudio: "AniDUB", Episode: 3},
		{VKID: "12", VoiceStudio: "AniDUB", Episode: 4},
	}}
	u, err := CVHThumbnail(context.Background(), c, pl, 3, false)
	if err != nil || !strings.HasSuffix(u, "id=11") || len(asked) != 1 {
		t.Fatalf("кадр %q, запросы %v, err %v", u, asked, err)
	}
	if _, err := CVHThumbnail(context.Background(), c, pl, 9, false); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("у несуществующей серии ожидался ErrNotFound: %v", err)
	}
}
