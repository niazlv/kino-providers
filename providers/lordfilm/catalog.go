package lordfilm

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/niazleushkin/kino/internal/domain/catalog"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// Каталог площадки — весь каталог балансера, а не только сериалы сайта.
//
// Сайт показывает ~3,5 тыс. сериалов, а у балансера по тому же токену
// ~67 тыс. фильмов и ~19 тыс. сериалов, аниме и ТВ-шоу — больше, чем у
// kinopub (2026-11-15). Пока фильмы досбирались только по номерам при
// открытии тайтла, без kinopub их не было бы вовсе: ни в поиске, ни в
// новинках. Обход сайта остался запасным — на случай, если API перестанет
// отдавать списки этому токену.

// deltaMargin — запас назад от курсора обхода. Порядок в списках внутри
// дня не строгий, а лишняя страница стоит одного запроса.
const deltaMargin = 3 * time.Hour

// maxDeltaPages — потолок страниц на список и на ленту серий при обходе
// по изменениям: лента — ~15 страниц в сутки, и если курсор старше
// нескольких дней, остальное доберёт ночной полный обход.
const maxDeltaPages = 100

// maxFullPages — потолок полного обхода одного списка: у фильмов ~2255
// страниц, и десять тысяч — уже ошибка пагинации, а не каталог.
const maxFullPages = 10000

// errNoLists — API не отдаёт списки (первая же страница не вышла):
// площадка идёт старым обходом сайта.
var errNoLists = errors.New("lordfilm: списки балансера недоступны")

// walkAPI обходит каталог балансера: целиком, если since нулевое, иначе —
// новое в списках и сериалы с новыми сериями из ленты.
func (p *Provider) walkAPI(ctx context.Context, since time.Time, fn func(dp.Title) error) error {
	var cutoff time.Time
	limit := maxFullPages
	if !since.IsZero() {
		cutoff = since.Add(-deltaMargin)
		limit = maxDeltaPages
	}
	seen := map[string]bool{}
	emit := func(l embeds.AllohaListed) error {
		if seen[l.Title.TokenMovie] {
			return nil
		}
		seen[l.Title.TokenMovie] = true
		if !cutoff.IsZero() {
			// Свежее скоро откроют — пусть серии и плеер не спрашивают
			// API заново. Полный обход в кеш не кладётся: девяносто тысяч
			// записей вытеснили бы то, что сейчас смотрят.
			p.titles.Put(l.Title.TokenMovie, l.Title)
		}
		return fn(listedTitle(l))
	}
	first := true
	for _, list := range embeds.AllohaLists {
		for page := 1; page <= limit; page++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			items, more, err := p.alloha.List(ctx, list, page)
			if err != nil {
				if first {
					return errors.Join(errNoLists, err)
				}
				return err
			}
			first = false
			fresh := false
			for _, it := range items {
				if !cutoff.IsZero() && it.Date.Before(cutoff) {
					continue
				}
				fresh = true
				if err := emit(it); err != nil {
					return err
				}
			}
			// По изменениям: страница целиком старше курсора — дальше
			// только старое.
			if !more || len(items) == 0 || (!cutoff.IsZero() && !fresh) {
				break
			}
		}
	}
	if cutoff.IsZero() {
		return nil
	}
	return p.walkFeed(ctx, cutoff, seen, fn)
}

// walkFeed — сериалы, у которых после cutoff вышли серии. Новая серия
// старого сериала его места в списке не меняет, видна она только в ленте.
func (p *Provider) walkFeed(ctx context.Context, cutoff time.Time, seen map[string]bool, fn func(dp.Title) error) error {
	var tokens []string
	// newest — когда у сериала вышла последняя серия из ленты: это и есть
	// его обновление («Свежие серии» сортируются по нему).
	newest := map[string]time.Time{}
	for page := 1; page <= maxDeltaPages; page++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		items, more, err := p.alloha.Last(ctx, page)
		if err != nil {
			// Лента — дополнение: новые тайтлы списков уже отданы, а серии
			// отслеживаемого добирает и добор серий.
			break
		}
		older := false
		for _, u := range items {
			if u.Date.Before(cutoff) {
				older = true
				continue
			}
			if u.Date.After(newest[u.TokenMovie]) {
				newest[u.TokenMovie] = u.Date
			}
			if !seen[u.TokenMovie] && !slices.Contains(tokens, u.TokenMovie) {
				tokens = append(tokens, u.TokenMovie)
			}
		}
		if !more || len(items) == 0 || older {
			break
		}
	}
	for _, tok := range tokens {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Вышла серия — сохранённое произведение устарело.
		p.titles.Delete(tok)
		t, err := p.title(ctx, tok)
		if err != nil {
			// Одна запись ленты не должна рвать весь обход.
			continue
		}
		seen[tok] = true
		ti := toTitle(t)
		ti.UpdatedAt = newest[tok]
		if err := fn(ti); err != nil {
			return err
		}
	}
	return nil
}

// listedTitle — тайтл из списка: вид и аниме — по категории балансера,
// даты — по дате списка.
func listedTitle(l embeds.AllohaListed) dp.Title {
	t := toTitle(l.Title)
	if l.Serial() {
		t.Kind = "series"
	}
	if l.Anime() && !catalog.IsAnime(t.Genres) {
		// Склейка и разделы витрины узнают аниме по жанру.
		t.Genres = append(slices.Clone(t.Genres), "Аниме")
	}
	if !l.Date.IsZero() {
		// Дата списка — появление у балансера или его обновление, точнее
		// балансер не говорит. Для новинок этого хватает: у kinopub
		// старый фильм, добавленный сегодня, тоже новинка.
		t.CreatedAt = l.Date
		t.UpdatedAt = l.Date
	}
	return t
}
