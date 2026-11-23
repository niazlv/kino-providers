package kinopub

import (
	"context"
	"fmt"
	"strconv"
	"time"

	kp "github.com/niazlv/kinopub-downloader/pkg/kinopub"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

// ImportWatchHistory отдаёт накопленные позиции просмотра.
//
// Стоит N+1 запрос: список просматриваемого не содержит позиций внутри
// серий, они приходят только с деталями тайтла. Для однократного переноса
// это приемлемо — в отличие от регулярной синхронизации, ради которой
// такую цену платить не стоило бы.
//
// Ошибка по одному тайтлу не отменяет остальные: перенести часть истории
// лучше, чем не перенести ничего.
func (p *Provider) ImportWatchHistory(ctx context.Context, fn func(dp.WatchRecord) error) error {
	items, err := p.api.Watching(ctx)
	if err != nil {
		return fmt.Errorf("kinopub: список просматриваемого: %w", err)
	}
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		detail, err := p.api.Item(ctx, strconv.Itoa(it.ID))
		if err != nil {
			continue
		}
		ref := kernel.ProviderRef{ProviderID: ProviderID, ItemID: strconv.Itoa(it.ID)}

		for _, s := range detail.Seasons {
			for _, v := range s.Episodes {
				if !v.Watching.Started() {
					continue
				}
				if err := fn(record(ref, seasonOf(s.Number, v), v)); err != nil {
					return err
				}
			}
		}
		// Фильм — один «эпизод», как и в остальном контракте.
		if len(detail.Seasons) == 0 {
			for _, v := range detail.Videos {
				if !v.Watching.Started() {
					continue
				}
				if err := fn(record(ref, 0, v)); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

func record(ref kernel.ProviderRef, season int, v kp.Video) dp.WatchRecord {
	no := v.Number
	if no == 0 {
		no = 1
	}
	return dp.WatchRecord{
		Ref:         ref,
		SeasonNo:    season,
		EpisodeNo:   no,
		PositionSec: v.Watching.Time,
		DurationSec: v.Duration,
		Completed:   v.Watching.Status > 0,
	}
}

// Watchlist отдаёт список «я смотрю» — ровно то, что видно во вкладке
// у площадки.
//
// Стоит ДВА запроса на весь список, потому что позиции внутри серий сюда
// не входят: их даёт только детальный запрос по тайтлу, и тянуть их для
// двухсот тайтлов сразу незачем — точная секунда нужна в момент нажатия
// «смотреть», а не при входе на главную.
func (p *Provider) Watchlist(ctx context.Context) ([]dp.Title, error) {
	items, err := p.api.Watching(ctx)
	if err != nil {
		return nil, fmt.Errorf("kinopub: список просматриваемого: %w", err)
	}
	out := make([]dp.Title, 0, len(items))
	for _, it := range items {
		out = append(out, dp.Title{
			Ref:    kernel.ProviderRef{ProviderID: ProviderID, ItemID: strconv.Itoa(it.ID)},
			Kind:   kindOf(it.Type),
			Title:  it.Title,
			Poster: it.Posters.PosterURL(),
		})
	}
	return out, nil
}

// RecentHistory отдаёт журнал просмотров не старше since — с настоящей
// датой каждой серии. Запрос на двадцать записей; повтор одной серии в
// журнале отдаётся один раз, самый свежий.
func (p *Provider) RecentHistory(ctx context.Context, since time.Time) ([]dp.WatchRecord, error) {
	entries, err := p.api.HistorySince(ctx, since)
	if err != nil {
		return nil, fmt.Errorf("kinopub: журнал просмотров: %w", err)
	}
	type key struct {
		item   int
		season int
		ep     int
	}
	seen := map[key]bool{}
	out := make([]dp.WatchRecord, 0, len(entries))
	for _, e := range entries {
		ref := kernel.ProviderRef{ProviderID: ProviderID, ItemID: strconv.Itoa(e.Item.ID)}
		season := 0
		if kindOf(e.Item.Type) != "movie" {
			season = e.Media.SNumber
		}
		rec := record(ref, season, e.Media)
		k := key{e.Item.ID, rec.SeasonNo, rec.EpisodeNo}
		if seen[k] {
			continue
		}
		seen[k] = true
		// Позиция — из журнала, а не из деталей серии: в журнале она та, что
		// была на момент просмотра. Досмотрена ли — решит DeriveStatus.
		rec.PositionSec, rec.Completed = e.Time, false
		rec.WatchedAt = e.LastSeenTime()
		out = append(out, rec)
	}
	return out, nil
}

// BookmarkFolders отдаёт папки закладок аккаунта — один запрос.
func (p *Provider) BookmarkFolders(ctx context.Context) ([]dp.BookmarkFolder, error) {
	fs, err := p.api.BookmarkFolders(ctx)
	if err != nil {
		return nil, fmt.Errorf("kinopub: папки закладок: %w", err)
	}
	out := make([]dp.BookmarkFolder, 0, len(fs))
	for _, f := range fs {
		out = append(out, dp.BookmarkFolder{ID: strconv.Itoa(f.ID), Title: f.Title, Count: f.Count})
	}
	return out, nil
}

// BookmarkFolder отдаёт тайтлы папки. Запрос на каждые двадцать тайтлов,
// без деталей: элементы папки несут то же, что страница каталога, и этого
// хватает, чтобы завести тайтл, которого у нас ещё нет.
func (p *Provider) BookmarkFolder(ctx context.Context, id string) ([]dp.Title, error) {
	n, err := strconv.Atoi(id)
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("kinopub: папка %q: %w", id, kernel.ErrInvalidInput)
	}
	items, err := p.api.BookmarkItems(ctx, n)
	if err != nil {
		return nil, fmt.Errorf("kinopub: папка %s: %w", id, err)
	}
	out := make([]dp.Title, 0, len(items))
	for _, it := range items {
		out = append(out, toTitle(it))
	}
	return out, nil
}

// WatchHistoryFor отдаёт позиции ОДНОГО тайтла. Ленивая половина переноса:
// вызывается, когда тайтл действительно открыли.
func (p *Provider) WatchHistoryFor(ctx context.Context, ref kernel.ProviderRef) ([]dp.WatchRecord, error) {
	detail, err := p.api.Item(ctx, ref.ItemID)
	if err != nil {
		return nil, fmt.Errorf("kinopub: позиции %s: %w", ref, err)
	}
	var out []dp.WatchRecord
	for _, s := range detail.Seasons {
		for _, v := range s.Episodes {
			if v.Watching.Started() {
				out = append(out, record(ref, seasonOf(s.Number, v), v))
			}
		}
	}
	if len(detail.Seasons) == 0 {
		for _, v := range detail.Videos {
			if v.Watching.Started() {
				out = append(out, record(ref, 0, v))
				break
			}
		}
	}
	return out, nil
}
