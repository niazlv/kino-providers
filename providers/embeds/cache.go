package embeds

import (
	"sync"
	"time"
)

// Cache — короткий кеш ответов площадки.
//
// Открытие страницы тайтла, список серий и резолв первой серии идут друг за
// другом и спрашивают одно и то же. Без кеша это втрое больше запросов к
// сайту, у которого нет API и который мы обходим вежливо.
type Cache[K comparable, V any] struct {
	ttl time.Duration
	max int

	mu sync.Mutex
	m  map[K]entry[V]
}

type entry[V any] struct {
	v  V
	at time.Time
}

func NewCache[K comparable, V any](ttl time.Duration, max int) *Cache[K, V] {
	return &Cache[K, V]{ttl: ttl, max: max, m: map[K]entry[V]{}}
}

func (c *Cache[K, V]) Get(k K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok || time.Since(e.at) > c.ttl {
		var zero V
		return zero, false
	}
	return e.v, true
}

func (c *Cache[K, V]) Put(k K, v V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= c.max {
		// Переполнение — выбрасываем протухшее, а если его нет, всё: кеш
		// короткий, и точное вытеснение по давности здесь не окупается.
		for key, e := range c.m {
			if time.Since(e.at) > c.ttl {
				delete(c.m, key)
			}
		}
		if len(c.m) >= c.max {
			c.m = map[K]entry[V]{}
		}
	}
	c.m[k] = entry[V]{v: v, at: time.Now()}
}

// Delete забывает ответ: площадка сообщила, что он устарел.
func (c *Cache[K, V]) Delete(k K) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, k)
}
