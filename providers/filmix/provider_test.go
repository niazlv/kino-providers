package filmix

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

// fakeAPI — API приложения на ответах, снятых 2026-11-15 гостем.
func fakeAPI(t *testing.T) *Provider {
	t.Helper()
	read := func(name string) []byte {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("user_dev_id") == "" || !q.Has("user_dev_token") ||
			strings.Contains(r.UserAgent(), "Mozilla") {
			// Без параметров приложения API отвечает пусто, браузеру —
			// карточкой без файлов (здесь — тоже пусто).
			_, _ = w.Write([]byte(`[]`))
			return
		}
		switch {
		case r.URL.Path == "/api/v2/search" && q.Get("story") == "Interstellar":
			_, _ = w.Write(read("search_interstellar.json"))
		case r.URL.Path == "/api/v2/search":
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/api/v2/post/81482":
			_, _ = w.Write(read("post_movie.json"))
		case r.URL.Path == "/api/v2/post/112983":
			_, _ = w.Write(read("post_serial.json"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	p := New(srv.Client(), srv.URL, "", 0)
	p.c.SetHostGap("127.0.0.1", 0)
	return p
}

func TestVoiceTitle(t *testing.T) {
	for raw, want := range map[string]string{
		"Дубляж [Rus, Amedia]":                     "Amedia",
		"Дубляж [Rus, 4K, SDR]":                    "Дубляж",
		"Дубляж [HDR10+, 4K, +UA]":                 "Дубляж",
		"MVO [1080, Ukr, UATeam / НеЗупиняйПрод.]": "UATeam / НеЗупиняйПрод. (укр.)",
		"Дубляж [1080+, Ukr, Postmodern]":          "Postmodern (укр.)",
		"LostFilm ":                                "LostFilm",
		"HEVC 4К AC3":                              "HEVC 4К AC3",
	} {
		if got := voiceTitle(raw); got != want {
			t.Errorf("%q → %q, ждали %q", raw, got, want)
		}
	}
}

// Фильм гостем: 720p, русская озвучка первой, украинская — последней,
// HDR и HEVC без поддержки HEVC отброшены (у гостя они и так только 4K).
func TestResolveMovieGuest(t *testing.T) {
	p := fakeAPI(t)
	src, err := p.Resolve(context.Background(), dp.ResolveRequest{
		Ref:    kernel.ProviderRef{ProviderID: ProviderID, ItemID: "81482"},
		Client: dp.ClientProfile{MaxHeight: 2160},
	})
	if err != nil {
		t.Fatal(err)
	}
	if src.Protocol != "PROGRESSIVE" || !strings.HasSuffix(src.URL, "_720.mp4") ||
		src.Variant != "Дубляж [Rus, 4K, SDR]" || len(src.Renditions) != 1 || src.Renditions[0].Height != 720 ||
		len(src.AllowedOrigins) != 1 || src.AllowedOrigins[0] != "werkecdn.me" {
		t.Fatalf("источник: %+v", src)
	}
	if len(src.Variants) != 2 || src.Variants[1].Title != "Postmodern (укр.)" {
		t.Fatalf("варианты: %+v", src.Variants)
	}
	// Клиент просит не выше 480p — 480p.
	src, err = p.Resolve(context.Background(), dp.ResolveRequest{
		Ref: kernel.ProviderRef{ProviderID: ProviderID, ItemID: "81482"}, Client: dp.ClientProfile{MaxHeight: 480},
	})
	if err != nil || !strings.HasSuffix(src.URL, "_480.mp4") {
		t.Fatalf("480p: %v %s", err, src.URL)
	}
}

// С подпиской (токен) и HEVC у клиента — 4K и HDR-озвучка тоже в списке.
func TestResolveMovieWithToken(t *testing.T) {
	p := fakeAPI(t)
	p.maxHeight = 2160
	src, err := p.Resolve(context.Background(), dp.ResolveRequest{
		Ref:    kernel.ProviderRef{ProviderID: ProviderID, ItemID: "81482"},
		Client: dp.ClientProfile{MaxHeight: 2160, Codecs: []string{"avc1", "hvc1"}},
	})
	if err != nil || !strings.HasSuffix(src.URL, "_2160.mp4") || len(src.Variants) != 4 {
		t.Fatalf("4K: %v %s %+v", err, src.URL, src.Variants)
	}
}

func TestResolveSerialByLabel(t *testing.T) {
	p := fakeAPI(t)
	src, err := p.Resolve(context.Background(), dp.ResolveRequest{
		Ref:    kernel.ProviderRef{ProviderID: ProviderID, ItemID: "112983"},
		Season: 1, Episode: 2, VariantLabel: "LostFilm",
		Client: dp.ClientProfile{MaxHeight: 1080},
	})
	if err != nil || src.Variant != "LostFilm " || !strings.Contains(src.URL, "s01e02_720.mp4") {
		t.Fatalf("серия по подписи: %v %+v", err, src)
	}
	if _, err := p.Resolve(context.Background(), dp.ResolveRequest{
		Ref: kernel.ProviderRef{ProviderID: ProviderID, ItemID: "112983"}, Season: 9, Episode: 1,
	}); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("нет серии: %v", err)
	}
}

func TestEpisodesAndVoices(t *testing.T) {
	p := fakeAPI(t)
	ref := kernel.ProviderRef{ProviderID: ProviderID, ItemID: "112983"}
	eps, err := p.Episodes(context.Background(), ref)
	if err != nil || len(eps) != 6 || eps[0].SeasonNo != 1 || eps[3].SeasonNo != 2 || eps[3].EpisodeNo != 1 ||
		eps[0].DurationSec != 55*60 || !eps[0].DurationApprox {
		t.Fatalf("серии: %v %+v", err, eps)
	}
	vs, err := p.Voices(context.Background(), ref, 1, 1)
	if err != nil || len(vs) != 3 || vs[0].Title != "Amedia" || vs[1].Title != "LostFilm" ||
		vs[2].Title != "UATeam / НеЗупиняйПрод. (укр.)" {
		t.Fatalf("озвучки: %v %+v", err, vs)
	}
}

// Находка по названию засчитывается при совпадении названия, года и вида —
// и получает номера тайтла, чтобы склейка привязала её к нему.
func TestLookupByName(t *testing.T) {
	p := fakeAPI(t)
	ids := dp.ExternalIDs{
		Kinopoisk: "258687", IMDB: "tt0816692",
		Title: "Интерстеллар / Interstellar", Original: "Interstellar", Year: 2014, Kind: "movie",
	}
	got, err := p.Lookup(context.Background(), ids)
	if err != nil || got.Ref.ItemID != "81482" || got.Kinopoisk != "258687" || got.IMDB != "tt0816692" ||
		got.Kind != "movie" || got.Year != 2014 {
		t.Fatalf("находка: %v %+v", err, got)
	}
	for name, bad := range map[string]dp.ExternalIDs{
		"другой год":   {Kinopoisk: "1", Title: "Интерстеллар", Original: "Interstellar", Year: 2015},
		"другой вид":   {Kinopoisk: "1", Title: "Интерстеллар", Original: "Interstellar", Year: 2014, Kind: "series"},
		"без номеров":  {Title: "Интерстеллар", Original: "Interstellar", Year: 2014},
		"без названия": {Kinopoisk: "1", Year: 2014},
	} {
		if _, err := p.Lookup(context.Background(), bad); !errors.Is(err, kernel.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
