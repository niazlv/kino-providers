package anilibria

import (
	"context"
	"encoding/json"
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

// fakeAPI отдаёт ответы, снятые с api.anilibria.app 2026-10-03.
func fakeAPI(t *testing.T) (*Provider, *[]string) {
	t.Helper()
	read := func(name string) []byte {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.RequestURI())
		switch {
		case r.URL.Path == "/api/v1/anime/releases/9542":
			_, _ = w.Write(read("release_9542.json"))
		case r.URL.Path == "/api/v1/anime/releases/10296":
			_, _ = w.Write(read("release_10296_movie.json"))
		case r.URL.Path == "/api/v1/anime/releases/latest":
			_, _ = w.Write([]byte(`[{"id":1,"name":{"main":"x"}}]`))
		case r.URL.Path == "/api/v1/app/search/releases":
			_, _ = w.Write(read("search_frieren.json"))
		case r.URL.Path == "/api/v1/anime/catalog/releases":
			// Фикстура — первая страница настоящего каталога; здесь каталог
			// из неё одной, иначе обход прошёл бы все страницы оригинала.
			var pg map[string]any
			if err := json.Unmarshal(read("catalog_page1.json"), &pg); err != nil {
				t.Fatal(err)
			}
			pg["meta"].(map[string]any)["pagination"].(map[string]any)["total_pages"] = 1
			_ = json.NewEncoder(w).Encode(pg)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.Client(), srv.URL+"/api/v1"), &hits
}

func TestTitle(t *testing.T) {
	p, _ := fakeAPI(t)
	ti, err := p.Title(context.Background(), kernel.ProviderRef{ProviderID: ProviderID, ItemID: "9542"})
	if err != nil {
		t.Fatal(err)
	}
	if ti.Title != "Провожающая в последний путь Фрирен / Sousou no Frieren" || ti.MAL != "52991" ||
		ti.Kind != "series" || ti.SeasonNo != 1 || ti.Year != 2023 || !ti.Finished {
		t.Fatalf("тайтл: %+v", ti)
	}
	if !strings.HasPrefix(ti.Poster, "http://127.0.0.1") || !strings.Contains(ti.Poster, "/storage/releases/posters/9542/") {
		t.Fatalf("постер: %q", ti.Poster)
	}
	if ti.Genres[0] != "Аниме" || len(ti.Genres) < 2 {
		t.Fatalf("жанры: %v", ti.Genres)
	}
}

func TestEpisodes(t *testing.T) {
	p, _ := fakeAPI(t)
	eps, err := p.Episodes(context.Background(), kernel.ProviderRef{ProviderID: ProviderID, ItemID: "9542"})
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 28 {
		t.Fatalf("серий %d, want 28", len(eps))
	}
	e := eps[1]
	if e.SeasonNo != 1 || e.EpisodeNo != 2 || e.DurationSec != 1560 || e.DurationApprox ||
		e.Title != "Дело-то вовсе не в магии!" || !strings.Contains(e.Thumbnail, "/storage/releases/episodes/previews/9542/2/") {
		t.Fatalf("серия: %+v", e)
	}
}

// Разметка Анилибрии — с её же файла: едет в источнике как точная.
func TestResolve(t *testing.T) {
	p, _ := fakeAPI(t)
	ref := kernel.ProviderRef{ProviderID: ProviderID, ItemID: "9542"}
	src, err := p.Resolve(context.Background(), dp.ResolveRequest{Ref: ref, Season: 1, Episode: 2,
		Client: dp.ClientProfile{MaxHeight: 720, SupportsHLS: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(src.URL, "/9542/2/720/") || src.Protocol != "HLS" || src.AllowedOrigins[0] != "libria.fun" {
		t.Fatalf("поток: %s %v", src.URL, src.AllowedOrigins)
	}
	if src.Variant != variantID || len(src.Variants) != 1 || src.Variants[0].Title != "AniLibria" {
		t.Fatalf("варианты: %+v", src.Variants)
	}
	want := []dp.Segment{{Kind: dp.SegIntro, StartMS: 1000, EndMS: 89000}}
	if len(src.Segments) != 1 || src.Segments[0] != want[0] {
		t.Fatalf("разметка: %+v", src.Segments)
	}
	if len(src.Renditions) != 3 {
		t.Fatalf("качества: %+v", src.Renditions)
	}
	// Сегменты CDN без браузерного User-Agent отдают 404 (сверено 2026-11-23):
	// подпись едет в тикете, шлюз ставит её сам.
	if ua := src.Headers["User-Agent"]; !strings.HasPrefix(ua, "Mozilla/5.0") {
		t.Fatalf("User-Agent для CDN: %q", ua)
	}

	// Без ограничения — лучшее.
	src, err = p.Resolve(context.Background(), dp.ResolveRequest{Ref: ref, Season: 1, Episode: 2})
	if err != nil || !strings.Contains(src.URL, "/9542/2/1080/") {
		t.Fatalf("лучшее качество: %s %v", src.URL, err)
	}

	if _, err := p.Resolve(context.Background(), dp.ResolveRequest{Ref: ref, Season: 1, Episode: 99}); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("нет серии: err = %v", err)
	}
}

func TestMovie(t *testing.T) {
	p, _ := fakeAPI(t)
	ref := kernel.ProviderRef{ProviderID: ProviderID, ItemID: "10296"}
	ti, err := p.Title(context.Background(), ref)
	if err != nil || ti.Kind != "movie" || ti.SeasonNo != 0 {
		t.Fatalf("фильм: %+v %v", ti, err)
	}
	eps, err := p.Episodes(context.Background(), ref)
	if err != nil || len(eps) != 1 || eps[0].SeasonNo != 0 || eps[0].EpisodeNo != 1 || eps[0].DurationSec != 7068 {
		t.Fatalf("серии фильма: %+v %v", eps, err)
	}
	src, err := p.Resolve(context.Background(), dp.ResolveRequest{Ref: ref, Episode: 1})
	if err != nil {
		t.Fatal(err)
	}
	want := dp.Segment{Kind: dp.SegOutro, StartMS: 6_554_000, EndMS: 7_066_000}
	if len(src.Segments) != 1 || src.Segments[0] != want {
		t.Fatalf("разметка фильма: %+v", src.Segments)
	}
}

func TestSearch(t *testing.T) {
	p, _ := fakeAPI(t)
	found, err := p.Search(context.Background(), "frieren", 5)
	if err != nil || len(found) != 2 {
		t.Fatalf("поиск: %d %v", len(found), err)
	}
	if found[0].MAL != "52991" || found[1].Ref.ItemID != "10085" {
		t.Fatalf("находки: %+v", found)
	}
}

// Обход по курсору кончается на первом релизе старше курсора.
func TestChangedSince(t *testing.T) {
	p, hits := fakeAPI(t)
	var all []dp.Title
	if err := p.ChangedSince(context.Background(), time.Time{}, func(t dp.Title) error {
		all = append(all, t)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("каталог: %d", len(all))
	}
	// Страница фикстуры — первая из многих, но тест-сервер всегда отдаёт
	// её же: обход полного каталога упёрся бы в потолок. Курсор между
	// первым и вторым релизом обрывает обход на втором.
	cut := all[0].UpdatedAt.Add(-time.Second)
	if !all[1].UpdatedAt.Before(cut) {
		t.Skip("в фикстуре одинаковые даты свежести")
	}
	*hits = nil
	var fresh []dp.Title
	if err := p.ChangedSince(context.Background(), cut, func(t dp.Title) error {
		fresh = append(fresh, t)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(fresh) != 1 || len(*hits) != 1 {
		t.Fatalf("по курсору: %d тайтлов, %d запросов", len(fresh), len(*hits))
	}
	if !strings.Contains((*hits)[0], "FRESH_AT_DESC") {
		t.Fatalf("запрос без сортировки: %s", (*hits)[0])
	}
}

// В общем списке озвучек площадка — одна студия, и она сходится с
// AniLibria других площадок (ADR-0011); серии нет — нет и озвучки.
func TestVoices(t *testing.T) {
	p, _ := fakeAPI(t)
	ref := kernel.ProviderRef{ProviderID: ProviderID, ItemID: "9542"}
	vs, err := p.Voices(context.Background(), ref, 1, 2)
	if err != nil || len(vs) != 1 || dp.VoiceKey(vs[0].Title) != dp.VoiceKey("AnilibriaTV") || vs[0].Variant != variantID {
		t.Fatalf("озвучки: %+v %v", vs, err)
	}
	if _, err := p.Voices(context.Background(), ref, 1, 99); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("нет серии: %v", err)
	}
}
