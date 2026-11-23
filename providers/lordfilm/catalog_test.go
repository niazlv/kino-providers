package lordfilm

import (
	"context"
	"slices"
	"testing"
	"time"

	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

// Полный обход идёт по спискам балансера — весь его каталог, фильмы тоже, —
// а сайт не открывается вовсе.
func TestProvider_FullWalkAPILists(t *testing.T) {
	f := newFakeSite(t)
	f.lists = true
	p := f.provider()
	var got []dp.Title
	if err := p.ChangedSince(context.Background(), time.Time{}, func(ti dp.Title) error {
		got = append(got, ti)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Фильмов 2 (вторая страница пуста), сериал 1, аниме 2; остальные
	// списки пусты.
	if len(got) != 5 {
		t.Fatalf("тайтлов %d: %+v", len(got), got)
	}
	if n := f.pages.Load(); n != 0 {
		t.Fatalf("при живых списках открыто страниц сайта: %d", n)
	}
	if _, ok := f.listReqs.Load("movie/2"); !ok {
		t.Fatal("вторая страница фильмов не спрошена")
	}
	if _, ok := f.listReqs.Load("last/1"); ok {
		t.Fatal("полный обход читал ленту серий")
	}
	byKind := map[string]int{}
	for _, ti := range got {
		byKind[ti.Kind]++
		if ti.Ref.ProviderID != ProviderID || ti.Ref.ItemID == "" || ti.CreatedAt.IsZero() || ti.Title == "" {
			t.Fatalf("тайтл: %+v", ti)
		}
	}
	if byKind["movie"] != 4 || byKind["series"] != 1 {
		t.Fatalf("виды: %v", byKind)
	}
	// Аниме без жанра «аниме» у балансера получает его по категории.
	for _, ti := range got[3:] {
		if !slices.Contains(ti.Genres, "Аниме") {
			t.Fatalf("аниме без жанра: %+v", ti)
		}
	}
	if m := got[0]; m.Kinopoisk != "856339" || m.IMDB != "tt3976144" || m.Year != 2015 {
		t.Fatalf("фильм: %+v", m)
	}
}

// По изменениям — свежее из списков (с запасом назад) и сериалы, у которых
// в ленте вышли серии.
func TestProvider_DeltaAPILists(t *testing.T) {
	f := newFakeSite(t)
	f.lists = true
	p := f.provider()
	msk := time.FixedZone("MSK", 3*60*60)
	// Курсор 20:00 МСК: запас три часа захватывает фильм 18:19, но не
	// 16:10; сериал списка от 14.11.2026 и аниме старше.
	since := time.Date(2026, 11, 15, 20, 0, 0, 0, msk)
	var got []dp.Title
	if err := p.ChangedSince(context.Background(), since, func(ti dp.Title) error {
		got = append(got, ti)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Фильм из списка и сериал из ленты (у «Хейвена» вышли серии; второй
	// сериал ленты балансер уже не знает — пропущен).
	if len(got) != 2 || got[0].Kinopoisk != "856339" || got[1].Ref.ItemID != tokenMovie || got[1].Kind != "series" {
		t.Fatalf("по изменениям: %+v", got)
	}
	// Дата обновления — последней серии из ленты, «Свежие серии» по ней.
	if want := time.Date(2026, 11, 15, 22, 29, 46, 0, msk); !got[1].UpdatedAt.Equal(want) {
		t.Fatalf("дата обновления сериала из ленты: %v, ждали %v", got[1].UpdatedAt, want)
	}
	// Страница целиком старше курсора — дальше не листаем.
	if _, ok := f.listReqs.Load("serial/2"); ok {
		t.Fatal("сериалы листались дальше старой страницы")
	}
	if n := f.pages.Load(); n != 0 {
		t.Fatalf("открыто страниц сайта: %d", n)
	}
}
