package animegome

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	"github.com/niazleushkin/kino/providers/embeds"
)

// fakeSite отвечает на запросы видео серий файлами из testdata и
// записывает, что спрашивали. Неизвестный адрес — 503: так выглядит
// площадка, которая не ответила.
type fakeSite struct {
	mu     sync.Mutex
	files  map[string]string // путь → файл testdata
	status map[string]int    // путь → код ответа вместо файла
	asked  []string
}

func (f *fakeSite) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.asked = append(f.asked, r.URL.Path)
	f.mu.Unlock()
	code, body := http.StatusServiceUnavailable, []byte("{}")
	if c, ok := f.status[r.URL.Path]; ok {
		code = c
	} else if name, ok := f.files[r.URL.Path]; ok {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			return nil, err
		}
		code, body = http.StatusOK, b
	}
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
}

// zombie — «В поисках зомби» на 2026-11-15: шесть серий вышли, седьмая
// заведена анонсом «Эпизод выйдет 21 ноября».
func zombie(t *testing.T, status string, site *fakeSite) (*Provider, kernel.ProviderRef) {
	t.Helper()
	hc := &http.Client{Transport: site}
	p := New(hc)
	p.c = embeds.NewClient(hc, 0)
	slug := "v-poiskakh-zombi-4055"
	p.pages.Put(slug, titlePage{Slug: slug, ID: "4055", Title: "В поисках зомби", Status: status, Minutes: 23})
	var eps []episode
	for n, id := range []string{"53254", "54763", "54764", "54765", "54766", "54767", "54768"} {
		eps = append(eps, episode{Number: n + 1, ID: id})
	}
	p.players.Put(slug, playerInfo{Episodes: eps})
	return p, kernel.ProviderRef{ProviderID: ProviderID, ItemID: slug}
}

func numbers(t *testing.T, p *Provider, ref kernel.ProviderRef) []int {
	t.Helper()
	eps, err := p.Episodes(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, e := range eps {
		out = append(out, e.EpisodeNo)
	}
	return out
}

// Анонс следующей серии в каталог не попадает: иначе её показывали
// витрина и «Новые серии» на ТВ, а плеер отвечал «нет этой серии».
func TestEpisodesDropAnnounced(t *testing.T) {
	site := &fakeSite{files: map[string]string{
		"/player/videos/54768": "videos_unreleased.json",
		"/player/videos/54767": "videos_ep10.json",
	}}
	p, ref := zombie(t, "Онгоинг", site)
	if got := numbers(t, p, ref); !slices.Equal(got, []int{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("серии: %v", got)
	}
	// С конца и до первой вышедшей — не весь сезон.
	if !slices.Equal(site.asked, []string{"/player/videos/54768", "/player/videos/54767"}) {
		t.Fatalf("спрашивали: %v", site.asked)
	}
	// Вышедшая серия уже в кеше кнопок: резолв её не переспрашивает.
	if _, err := p.embedsFor(context.Background(), titlePage{Slug: ref.ItemID}, 6); err != nil {
		t.Fatal(err)
	}
	if len(site.asked) != 2 {
		t.Fatalf("серию 6 переспросили: %v", site.asked)
	}
	// А сама седьмая по-прежнему «не найдена» — с понятной причиной.
	_, err := p.embedsFor(context.Background(), titlePage{Slug: ref.ItemID}, 7)
	if !errors.Is(err, kernel.ErrNotFound) || !strings.Contains(err.Error(), "ещё не вышла") {
		t.Fatalf("серия 7: %v", err)
	}
}

// У вышедшего тайтла анонсов нет — и лишних запросов при обходе тоже.
func TestEpisodesFinishedNotChecked(t *testing.T) {
	site := &fakeSite{}
	p, ref := zombie(t, "Вышел", site)
	if got := numbers(t, p, ref); len(got) != 7 {
		t.Fatalf("серии: %v", got)
	}
	if len(site.asked) != 0 {
		t.Fatalf("спрашивали: %v", site.asked)
	}
}

// Площадка не ответила о последней серии — серия остаётся: лучше лишняя,
// чем пропавшая настоящая.
func TestEpisodesKeepUnchecked(t *testing.T) {
	site := &fakeSite{status: map[string]int{"/player/videos/54768": http.StatusServiceUnavailable}}
	p, ref := zombie(t, "Онгоинг", site)
	if got := numbers(t, p, ref); len(got) != 7 {
		t.Fatalf("серии: %v", got)
	}
}

// Анонсированный тайтл, у которого не вышло ничего: сверка не опрашивает
// сезон целиком.
func TestEpisodesAnnouncedTitleBounded(t *testing.T) {
	site := &fakeSite{files: map[string]string{}}
	hc := &http.Client{Transport: site}
	p := New(hc)
	p.c = embeds.NewClient(hc, 0)
	slug := "anons-1"
	p.pages.Put(slug, titlePage{Slug: slug, ID: "1", Status: "Анонс"})
	var eps []episode
	for n := 1; n <= 24; n++ {
		id := "a" + string(rune('A'+n))
		eps = append(eps, episode{Number: n, ID: id})
		site.files["/player/videos/"+id] = "videos_unreleased.json"
	}
	p.players.Put(slug, playerInfo{Episodes: eps})
	got := numbers(t, p, kernel.ProviderRef{ProviderID: ProviderID, ItemID: slug})
	if len(site.asked) != maxAnnounced || len(got) != 24-maxAnnounced {
		t.Fatalf("спросили %d, осталось %d", len(site.asked), len(got))
	}
}
