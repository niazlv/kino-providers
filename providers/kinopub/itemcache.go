package kinopub

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	kp "github.com/niazlv/kinopub-downloader/pkg/kinopub"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

// itemTTL — сколько ответ /items/{id} живёт в памяти.
//
// Резолв каждой серии — один и тот же запрос: ответ описывает весь тайтл, а
// серию из него выбирают уже здесь. Загрузчик, которому дали ссылку на
// сериал, просит манифест на каждую серию подряд — без кеша это десятки
// одинаковых запросов залпом, на что площадка отвечает 429. Минуты хватает,
// чтобы залп стал одним запросом, и мало, чтобы подписи ссылок (живут
// сутки) успели протухнуть.
const itemTTL = time.Minute

// itemCache — короткий кеш ответов площадки по тайтлу.
type itemCache struct {
	now  func() time.Time
	mu   sync.Mutex
	data map[string]cachedItem
}

type cachedItem struct {
	item kp.Item
	exp  time.Time
}

func newItemCache() *itemCache {
	return &itemCache{now: time.Now, data: make(map[string]cachedItem)}
}

// get отдаёт ответ из кеша или ходит за ним через fetch. Промах не держит
// замок: два одновременных промаха дадут два запроса, что для площадки
// незаметно, а вот выстраивать все резолвы в очередь за одним замком — нет.
func (c *itemCache) get(ctx context.Context, id string,
	fetch func(context.Context, string) (kp.Item, error)) (kp.Item, error) {
	c.mu.Lock()
	e, ok := c.data[id]
	now := c.now()
	c.mu.Unlock()
	if ok && now.Before(e.exp) {
		return e.item, nil
	}

	it, err := fetch(ctx, id)
	if err != nil {
		return kp.Item{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	now = c.now()
	// Протухшее вычищается по ходу: процесс живёт месяцами, и без этого
	// кеш рос бы на каждый когда-либо открытый тайтл.
	for k, v := range c.data {
		if !now.Before(v.exp) {
			delete(c.data, k)
		}
	}
	c.data[id] = cachedItem{item: it, exp: now.Add(itemTTL)}
	return it, nil
}

// item — /items/{id} через кеш.
// Темп повторов при ограничении со стороны площадки.
//
// Аккаунт один на всех: пока обходчик идёт по каталогу, площадка может
// попросить притормозить и того, кто просто нажал «смотреть». Обходчику
// не жалко подождать минуты, а здесь по ту сторону человек перед пустым
// плеером — поэтому пауза короткая, а попыток мало. Если и они не помогли,
// честнее сказать «занято», чем держать страницу.
const (
	itemRetries    = 2
	itemBackoffMin = 400 * time.Millisecond
)

func (p *Provider) item(ctx context.Context, id string) (kp.Item, error) {
	delay := itemBackoffMin
	for attempt := 0; ; attempt++ {
		it, err := p.items.get(ctx, id, p.api.Item)
		if err == nil {
			return it, nil
		}
		if !errors.Is(err, kp.ErrRateLimited) {
			return kp.Item{}, upstreamErr(err)
		}
		if attempt >= itemRetries {
			// Наружу уходит доменное «занято»: транспорт превратит его в 503,
			// и витрина предложит повторить вместо «Internal Server Error».
			return kp.Item{}, fmt.Errorf("%w: %w", kernel.ErrBusy, err)
		}
		select {
		case <-ctx.Done():
			return kp.Item{}, ctx.Err()
		case <-time.After(delay):
		}
		delay *= 3
	}
}

// upstreamErr переводит отказ библиотеки на язык домена.
//
// Без этого любой сбой kinopub уходил наверх «как есть»: воспроизведение
// не узнавало в нём повода спросить другую площадку, а транспорт — повода
// сказать что-то кроме «Internal Server Error». Отмену вызывающим не
// трогаем: это не отказ площадки, а ушедший человек.
func upstreamErr(err error) error {
	var api *kp.APIError
	switch {
	case errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, kp.ErrNotFound):
		return fmt.Errorf("%w: %w", kernel.ErrNotFound, err)
	case errors.Is(err, kp.ErrUnauthorized):
		// Токен отвергнут, и продлить его не вышло (это пробует транспорт,
		// см. kpauth): kinopub для нас нет, пока человек не перевыпустит
		// вход. Другие площадки есть; а плеер и админка скажут, почему.
		return fmt.Errorf("%w: %w", kernel.ErrReauth, err)
	case errors.As(err, &api) && api.Status < 500:
		return fmt.Errorf("%w: %w", kernel.ErrUnavailable, err)
	}
	// Остальное — до площадки не дошли или она сама лежит: сеть, прокси,
	// TLS, таймаут, её 5xx.
	return fmt.Errorf("%w: %w", kernel.ErrUnreachable, err)
}
