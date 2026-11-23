package kinopub

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	kp "github.com/niazlv/kinopub-downloader/pkg/kinopub"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

func TestItemCacheCollapsesRepeatsWithinTTL(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := newItemCache()
	c.now = func() time.Time { return now }

	calls := 0
	fetch := func(context.Context, string) (kp.Item, error) {
		calls++
		return kp.Item{ID: 42}, nil
	}
	for range 3 {
		it, err := c.get(context.Background(), "42", fetch)
		if err != nil || it.ID != 42 {
			t.Fatalf("get: %v, %+v", err, it)
		}
	}
	if calls != 1 {
		t.Fatalf("три резолва подряд должны стоить одного запроса, ушло %d", calls)
	}

	now = now.Add(itemTTL + time.Second)
	if _, err := c.get(context.Background(), "42", fetch); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("после TTL ответ обязан обновиться, запросов %d", calls)
	}
}

func TestItemCacheDoesNotKeepErrors(t *testing.T) {
	c := newItemCache()
	calls := 0
	fetch := func(context.Context, string) (kp.Item, error) {
		calls++
		if calls == 1 {
			return kp.Item{}, errors.New("площадка недоступна")
		}
		return kp.Item{ID: 7}, nil
	}
	if _, err := c.get(context.Background(), "7", fetch); err == nil {
		t.Fatal("ошибка площадки должна дойти до вызывающего")
	}
	it, err := c.get(context.Background(), "7", fetch)
	if err != nil || it.ID != 7 {
		t.Fatalf("повтор после ошибки: %v, %+v", err, it)
	}
	if calls != 2 {
		t.Fatalf("ошибка не должна кешироваться, запросов %d", calls)
	}
}

func TestItemCacheEvictsExpiredEntries(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := newItemCache()
	c.now = func() time.Time { return now }
	fetch := func(_ context.Context, id string) (kp.Item, error) { return kp.Item{ID: 1}, nil }

	_, _ = c.get(context.Background(), "a", fetch)
	now = now.Add(itemTTL + time.Second)
	_, _ = c.get(context.Background(), "b", fetch)
	if _, ok := c.data["a"]; ok {
		t.Fatal("протухшая запись должна уходить при следующей вставке")
	}
}

// Отказы библиотеки доходят до воспроизведения на языке домена: иначе оно
// не узнаёт в них повода взять запасную площадку.
func TestUpstreamErrSpeaksDomain(t *testing.T) {
	netErr := &url.Error{Op: "Get", URL: "https://api.service-kp.com/v1/items/1",
		Err: errors.New("proxyconnect tcp: connection refused")}
	cases := []struct {
		name string
		in   error
		want error
		not  error
	}{
		{"сеть", fmt.Errorf("request /items/1: %w", netErr), kernel.ErrUnreachable, nil},
		{"таймаут", fmt.Errorf("request /items/1: %w", context.DeadlineExceeded), kernel.ErrUnreachable, nil},
		{"5xx", &kp.APIError{Path: "/items/1", Status: 502}, kernel.ErrUnreachable, nil},
		{"4xx", &kp.APIError{Path: "/items/1", Status: 400}, kernel.ErrUnavailable, kernel.ErrUnreachable},
		{"нет тайтла", kp.ErrNotFound, kernel.ErrNotFound, kernel.ErrUnavailable},
		{"токен", kp.ErrUnauthorized, kernel.ErrReauth, kernel.ErrUnreachable},
	}
	for _, c := range cases {
		got := upstreamErr(c.in)
		if !errors.Is(got, c.want) || (c.not != nil && errors.Is(got, c.not)) {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	// Отмена — не отказ площадки: уходит как есть.
	if got := upstreamErr(fmt.Errorf("x: %w", context.Canceled)); errors.Is(got, kernel.ErrUnavailable) {
		t.Errorf("отмена стала недоступностью: %v", got)
	}
}
