package embeds

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

// Эталоны сняты прогоном функций плеера (zy, zZ, z9 из его JS) на тех же
// строках.
func TestAllohaUnscramble(t *testing.T) {
	cases := map[string]string{
		"ab":                          "ba",
		"abc":                         "bca",
		"abcdefghij":                  "cfbgjedhia",
		"0123456789abcdefghijklmnopq": "3la0qmg9pb41nch6od72jei8kf5",
	}
	for in, want := range cases {
		if got := AllohaUnscramble(in); got != want {
			t.Errorf("%q: %q, ждали %q", in, got, want)
		}
	}
	if got := string(allohaHighBit([]rune("abcdefghij"))); got != "jighcdefab" {
		t.Errorf("первый проход: %q", got)
	}
	if got := string(allohaLowBit([]rune("abcdefghij"))); got != "jafbhcgdie" {
		t.Errorf("второй проход: %q", got)
	}
	if got := allohaStride([]rune("abcdefghij")); got != "jeafbgchdi" {
		t.Errorf("третий проход: %q", got)
	}

	// Настоящая подпись со страницы плеера: после перестановки — base64
	// «метка|время|подпись».
	sign := "qjlANdNE5yH3kcl54Qh0SlTZ1VTTD11k1klSUBAxZlMJpBdx8yjxV3y4SUddUDmljTDzX20UNSVZScTMMNMMdMNc"
	raw, err := base64.StdEncoding.DecodeString(AllohaUnscramble(sign))
	if err != nil {
		t.Fatalf("не base64: %v", err)
	}
	if got := string(raw); got != "H6Dre16Ytv0|1790027081|c3hr7FqICSWYUeYGI37q7PL2r3YwKZxRCRwPjvNdRWc" {
		t.Fatalf("подпись: %q", got)
	}
}

func TestParseAllohaTitle_Serial(t *testing.T) {
	ti, err := ParseAllohaTitle(fixture(t, "alloha_api_serial.json"))
	if err != nil {
		t.Fatal(err)
	}
	if ti.Name != "Эта чёртова любовь" || ti.Original != "Ireon yeot gateun sarang" || ti.Year != 2026 ||
		ti.KP != "7946020" || ti.IMDB != "tt36955608" || ti.TMDB != "291496" ||
		ti.TokenMovie != "0600081315f3d4d1d6198b8481074f" {
		t.Fatalf("метаданные: %+v", ti)
	}
	if len(ti.Alternative) != 2 || ti.Alternative[1] != "Our Sticky Love" {
		t.Fatalf("другие названия: %q", ti.Alternative)
	}
	if len(ti.Genres) != 2 || ti.Genres[0] != "Мелодрама" {
		t.Fatalf("жанры: %q", ti.Genres)
	}
	if len(ti.Countries) != 1 || ti.Countries[0] != "Корея Южная" {
		t.Fatalf("страны: %q", ti.Countries)
	}
	if !ti.Serial() || len(ti.Seasons[1].Episodes) != 12 {
		t.Fatalf("сезоны: %+v", ti.Seasons)
	}
	ep := ti.Seasons[1].Episodes[12]
	if len(ep.Translations) != 3 || !strings.Contains(ep.Iframe, "episode=12") {
		t.Fatalf("серия 12: %+v", ep)
	}
}

func TestParseAllohaTitle_Movie(t *testing.T) {
	ti, err := ParseAllohaTitle(fixture(t, "alloha_api_movie.json"))
	if err != nil {
		t.Fatal(err)
	}
	if ti.Serial() || ti.Name != "Матрица" || ti.KP != "301" || ti.IMDB != "tt0133093" || ti.Minutes != 136 {
		t.Fatalf("фильм: %+v", ti)
	}
	if len(ti.Countries) != 2 || ti.Countries[0] != "США" {
		t.Fatalf("страны: %q", ti.Countries)
	}
	if len(ti.Translations) != 7 || ti.Iframe == "" {
		t.Fatalf("озвучки: %+v", ti.Translations)
	}
	var goblin bool
	for _, tr := range ti.Translations {
		goblin = goblin || tr.ID == "63" && tr.Name == "Гоблин" && strings.Contains(tr.Iframe, "translation=63")
	}
	if !goblin {
		t.Fatalf("Гоблин не разобран: %+v", ti.Translations)
	}
}

func TestParseAllohaTitle_NotFound(t *testing.T) {
	_, err := ParseAllohaTitle(fixture(t, "alloha_api_notfound.json"))
	if !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("ждали ErrNotFound, получили %v", err)
	}
	// Пустые списки у PHP — [], и это не повод отказывать.
	ti, err := ParseAllohaTitle([]byte(`{"status":"success","data":{"name":"X","token_movie":"t","id_kp":null,"seasons":[],"translation_iframe":[]}}`))
	if err != nil || ti.Serial() || ti.KP != "" {
		t.Fatalf("пустые списки: %+v %v", ti, err)
	}
}

func TestParseAllohaPlayer_Serial(t *testing.T) {
	p, err := ParseAllohaPlayer(string(fixture(t, "alloha_player_serial.html")))
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != "serial" || p.Token != "fixturealloha00000000000000000" || p.Sign == "" {
		t.Fatalf("плеер: %+v", p)
	}
	if p.Active.ID != "1600018" || p.Active.TranslationID != "126" || p.Active.Translation != "SoftBox" {
		t.Fatalf("активный файл: %+v", p.Active)
	}
	// 12 серий × 3 озвучки.
	if len(p.Files) != 36 {
		t.Fatalf("файлов %d", len(p.Files))
	}
	var sub AllohaFile
	for _, f := range p.Files {
		if f.Episode == 3 && f.TranslationID == "79" {
			sub = f
		}
	}
	if sub.ID != "1601495" || sub.BaseID != "1600183" || sub.Season != 1 || sub.Translation != "Субтитры" {
		t.Fatalf("субтитры серии 3: %+v", sub)
	}
}

// Сезон со спецвыпуском под номером 0 PHP отдаёт массивом, а не объектом —
// так пришёл 5-й сезон «Рика и Морти», и все его серии терялись.
func TestParseAllohaPlayer_SeasonAsArray(t *testing.T) {
	file := func(id, season, ep int, tr string) string {
		return fmt.Sprintf(`{"id":%d,"id_file":null,"seasons":%d,"episode":%d,"directors_cut":false,`+
			`"translation":"%s","id_translation":%s,"quality":"WEBRip"}`, id, season, ep, tr, strings.TrimPrefix(tr, "t"))
	}
	list := `{"type":"serial","active":` + file(13, 5, 13, "t208") + `,"all":{` +
		`"4":{"1":{"t208":` + file(41, 4, 1, "t208") + `}},` +
		`"5":[{"t208":` + file(50, 5, 0, "t208") + `},{"t208":` + file(51, 5, 1, "t208") + `,"t154":` + file(52, 5, 1, "t154") + `}]}}`
	p, err := ParseAllohaPlayer(`<meta name="viewporti" content="abc">` +
		`<script>const fileList = JSON.parse('` + list + `');</script>`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range p.Files {
		got[fmt.Sprintf("s%de%d/%s", f.Season, f.Episode, f.TranslationID)] = true
	}
	for _, k := range []string{"s4e1/208", "s5e0/208", "s5e1/208", "s5e1/154"} {
		if !got[k] {
			t.Errorf("нет файла %s: %v", k, got)
		}
	}

	// Тот же обычай PHP в ответе API: серии подряд с нуля — массивом.
	ti, err := ParseAllohaTitle([]byte(`{"status":"success","data":{"name":"X","token_movie":"t","seasons":` +
		`{"5":{"iframe":"s5","episodes":[{"iframe":"e0"},{"iframe":"e1","translation":{"208":{"translation":"HDrezka"}}}]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := ti.Seasons[5].Episodes[1]; !ok || e.Iframe != "e1" || len(e.Translations) != 1 || len(ti.Seasons[5].Episodes) != 1 {
		t.Fatalf("сезон массивом: %+v", ti.Seasons)
	}
}

func TestParseAllohaPlayer_Movie(t *testing.T) {
	p, err := ParseAllohaPlayer(string(fixture(t, "alloha_player_movie.html")))
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != "movie" || p.Active.TranslationID != "66" {
		t.Fatalf("фильм: %+v", p.Active)
	}
	byTr := map[string]AllohaFile{}
	for _, f := range p.Files {
		byTr[f.TranslationID] = f
	}
	if len(byTr) != 7 || byTr["154"].BaseID != byTr["66"].ID || byTr["63"].BaseID != "" {
		t.Fatalf("озвучки: %+v", byTr)
	}
}

func TestParseAllohaPlayer_Empty(t *testing.T) {
	_, err := ParseAllohaPlayer(`<div class="error_player">Контент не найден или недоступен в вашем регионе!</div>`)
	if !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("ждали ErrNotFound, получили %v", err)
	}
}

func TestParseAllohaMedia(t *testing.T) {
	m, err := ParseAllohaMedia(fixture(t, "alloha_bnsi_movie.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Audios) != 4 || !strings.HasPrefix(m.Audios[2].Label, "(Ukrainian)") || len(m.Subtitles) != 3 {
		t.Fatalf("дорожки: %+v", m)
	}
	if len(m.Audios[0].Qualities) != 6 || m.Until.IsZero() {
		t.Fatalf("качества: %+v", m.Audios[0])
	}

	now := time.UnixMilli(1790027400000)
	st, err := m.Stream(0, 0, false, "https://play.example", now)
	if err != nil {
		t.Fatal(err)
	}
	// Без AV1 — не выше 1080p.
	if st.Heights[0] != 1080 || !strings.Contains(st.URL, "/SIGNED") || st.AllowedOrigins[0] != "vkvideo.cloud" {
		t.Fatalf("поток: %+v", st)
	}
	if st.Headers["Origin"] != "https://play.example" || st.Protocol != "HLS" {
		t.Fatalf("заголовки: %+v", st.Headers)
	}
	if st.ExpiresAt.After(now.Add(3*time.Hour)) || st.ExpiresAt.Before(now.Add(30*time.Minute)) {
		t.Fatalf("срок: %v", st.ExpiresAt.Sub(now))
	}
	av1, _ := m.Stream(0, 0, true, "https://play.example", now)
	if av1.Heights[0] != 2160 {
		t.Fatalf("с AV1: %v", av1.Heights)
	}
	low, _ := m.Stream(0, 480, false, "https://play.example", now)
	if low.URL != m.Audios[0].Qualities[480] {
		t.Fatalf("480: %s", low.URL)
	}
	tiny, _ := m.Stream(0, 240, false, "https://play.example", now)
	if tiny.URL != m.Audios[0].Qualities[360] {
		t.Fatalf("меньше меньшего: %s", tiny.URL)
	}
	if _, err := m.Stream(9, 0, false, "", now); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("нет дорожки: %v", err)
	}

	if _, err := ParseAllohaMedia([]byte(`{"error":"Контент не найден"}`)); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("ошибка балансера: %v", err)
	}
}

// Сквозной путь: API → страница плеера → /bnsi с подписью.
func TestAllohaFlow(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/" && r.URL.Query().Get("kp") != "":
			if r.URL.Query().Get("token") != "tok" {
				w.WriteHeader(403)
				return
			}
			body := strings.ReplaceAll(string(fixture(t, "alloha_api_movie.json")), "https://play.hideogenius.com", srv.URL+"/p")
			_, _ = w.Write([]byte(body))
		case r.URL.Path == "/p/":
			if r.Header.Get("Referer") == "" {
				w.WriteHeader(404) // так и отвечает плеер без Referer
				return
			}
			_, _ = w.Write(fixture(t, "alloha_player_movie.html"))
		case strings.HasPrefix(r.URL.Path, "/bnsi/movies/"):
			borth := r.Header.Get("Borth")
			fp, sign, _ := strings.Cut(borth, "|")
			if r.Method != http.MethodPost || len(fp) != 64 || sign == "" ||
				r.FormValue("token") != "fixturealloha00000000000000000" ||
				r.Header.Get("X-Requested-With") != "XMLHttpRequest" || r.Header.Get("Origin") == "" {
				w.WriteHeader(404)
				return
			}
			if _, err := base64.StdEncoding.DecodeString(sign); err != nil {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write(fixture(t, "alloha_bnsi_movie.json"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	a := NewAlloha(NewClient(srv.Client(), 0), srv.URL, "tok")
	ctx := context.Background()
	ti, err := a.Lookup(ctx, "kp", "301")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ti.Iframe, srv.URL+"/p") {
		t.Fatalf("iframe: %s", ti.Iframe)
	}
	p, err := a.Player(ctx, ti.Iframe, "https://site.example/")
	if err != nil {
		t.Fatal(err)
	}
	if p.Origin != srv.URL {
		t.Fatalf("origin: %s", p.Origin)
	}
	m, err := a.Media(ctx, p, p.Active.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Audios) == 0 {
		t.Fatal("без дорожек")
	}
}

// Сериал в несколько сезонов: сезоны и серии — ключами-строками, у озвучки
// серии подпись в translation, а не в name.
func TestParseAllohaTitle_MultiSeason(t *testing.T) {
	ti, err := ParseAllohaTitle(fixture(t, "alloha_api_serial_multi.json"))
	if err != nil {
		t.Fatal(err)
	}
	if ti.Name != "Во все тяжкие" || ti.KP != "404900" || len(ti.Seasons) != 2 || len(ti.Seasons[2].Episodes) != 3 {
		t.Fatalf("сериал: %+v", ti)
	}
	var lost bool
	for _, tr := range ti.Seasons[1].Episodes[1].Translations {
		lost = lost || tr.Name == "LostFilm" && strings.Contains(tr.Iframe, "season=1&episode=1")
	}
	if !lost {
		t.Fatalf("озвучки серии: %+v", ti.Seasons[1].Episodes[1].Translations)
	}
}
