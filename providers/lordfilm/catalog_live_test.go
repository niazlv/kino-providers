package lordfilm_test

import (
	"context"
	"errors"
	"testing"
	"time"

	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

// Списки балансера живы и отдают свежее: обход по изменениям за последние
// сутки находит и новые тайтлы, и сериалы с новыми сериями, не открывая
// сайт. Обход останавливается на 60 тайтлах — весь каталог тут не нужен.
//
//	KINO_LIVE=1 go test ./providers/lordfilm/ -run LiveCatalog -v
func TestLiveCatalogDelta(t *testing.T) {
	p := liveProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	stop := errors.New("хватит")
	var got []dp.Title
	err := p.ChangedSince(ctx, time.Now().Add(-24*time.Hour), func(ti dp.Title) error {
		got = append(got, ti)
		if len(got) >= 60 {
			return stop
		}
		return nil
	})
	if err != nil && !errors.Is(err, stop) {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	withIDs := 0
	for _, ti := range got {
		kinds[ti.Kind]++
		if ti.Kinopoisk != "" || ti.IMDB != "" {
			withIDs++
		}
		if ti.Title == "" || ti.Ref.ItemID == "" || ti.UpdatedAt.IsZero() {
			t.Fatalf("тайтл без названия, номера или даты: %+v", ti)
		}
	}
	t.Logf("за сутки: %d тайтлов %v, с номерами КП/IMDb: %d", len(got), kinds, withIDs)
	if len(got) < 10 || kinds["movie"] == 0 {
		t.Fatalf("за сутки слишком мало свежего: %d %v", len(got), kinds)
	}
}
