package filmix_test

// Живая проверка против настоящего API Filmix. Выключена по умолчанию:
//
//	KINO_LIVE=1 go test ./providers/filmix/ -run Live -v
//
// FILMIX_API и FILMIX_TOKEN — как у площадки на сервере. Подписанные адреса в
// вывод не идут — только хосты и размеры.

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/filmix"
)

func TestLiveLookupResolve(t *testing.T) {
	if os.Getenv("KINO_LIVE") == "" {
		t.Skip("живые тесты выключены; включить: KINO_LIVE=1")
	}
	p := filmix.New(&http.Client{Timeout: 60 * time.Second}, os.Getenv("FILMIX_API"), os.Getenv("FILMIX_TOKEN"), 0)
	ctx := context.Background()
	if _, err := p.Describe(ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		ids     dp.ExternalIDs
		s, e    int
		minSize int64
	}{
		{dp.ExternalIDs{Kinopoisk: "258687", Title: "Интерстеллар / Interstellar", Original: "Interstellar", Year: 2014, Kind: "movie"}, 0, 0, 200 << 20},
		{dp.ExternalIDs{Kinopoisk: "464963", Title: "Игра престолов / Game of Thrones", Original: "Game of Thrones", Year: 2011, Kind: "series"}, 1, 1, 100 << 20},
	} {
		ti, err := p.Lookup(ctx, c.ids)
		if err != nil {
			t.Fatalf("%s: %v", c.ids.Title, err)
		}
		src, err := p.Resolve(ctx, dp.ResolveRequest{
			Ref: ti.Ref, Season: c.s, Episode: c.e, Client: dp.ClientProfile{MaxHeight: 1080},
		})
		if err != nil {
			t.Fatalf("%s: резолв: %v", c.ids.Title, err)
		}
		size := rangeSize(t, src)
		u, _ := url.Parse(src.URL)
		t.Logf("%s → filmix %s, %s, %dp, файл %d МБ, озвучек %d", c.ids.Title, ti.Ref.ItemID, u.Host,
			src.Renditions[0].Height, size>>20, len(src.Variants))
		// Заглушка вместо недоступного качества — 10 МБ.
		if size < c.minSize {
			t.Fatalf("%s: файл %d байт — похоже на заглушку", c.ids.Title, size)
		}
	}
	if _, err := p.Lookup(ctx, dp.ExternalIDs{Kinopoisk: "1", Title: "Интерстеллар", Original: "Interstellar", Year: 1999}); err == nil {
		t.Fatal("нашёлся «Интерстеллар» 1999 года")
	}
}

// rangeSize — полный размер файла из ответа на первый килобайт.
func rangeSize(t *testing.T, src dp.Source) int64 {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, src.URL, nil)
	for k, v := range src.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Range", "bytes=0-1023")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", req.URL.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("GET %s: HTTP %d", req.URL.Host, resp.StatusCode)
	}
	_, total, _ := strings.Cut(resp.Header.Get("Content-Range"), "/")
	n, _ := strconv.ParseInt(total, 10, 64)
	return n
}
