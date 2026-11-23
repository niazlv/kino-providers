package jutsu_test

// Живая проверка против настоящих площадок. Выключена по умолчанию:
//
//	KINO_LIVE=1 go test ./providers/jutsu/ -run Live -v
//	KINO_LIVE=1 KINO_LIVE_ONLY=jutsu_net ...   — одна площадка
//
// Запускать с российского адреса: jut-su.net и jutsu.tv иначе покажут
// трейлеры вместо плееров, а Kodik ответит «запрещено в стране». Подписанные
// адреса в вывод не идут — только хосты.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/niazlv/kinopub-downloader/pkg/browserhttp"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/jutsu"
)

func TestLive_Family(t *testing.T) {
	if os.Getenv("KINO_LIVE") == "" {
		t.Skip("живые тесты выключены; включить: KINO_LIVE=1")
	}
	var proxy *url.URL
	if s := os.Getenv("KINO_PROXY"); s != "" {
		proxy, _ = url.Parse(s)
	}
	hc := browserhttp.NewBrowserClient(proxy)
	hc.Timeout = 60 * time.Second

	cases := []struct {
		name, id, item, query string
		season, episode       int
		mal                   string
	}{
		// «Великий правитель» 2 сезон: CVH по MAL и Kodik.
		{"", jutsu.NetID, "9031", "великий правитель", 1, 1, "61556"},
		// «Бесконечный поезд»: фильм — Kodik /video/, CVH без серий.
		{"фильм", jutsu.NetID, "16", "бесконечный поезд", 0, 1, "40456"},
		{"", jutsu.TVID, "5432", "клевер", 1, 1, "61967"},
		{"", jutsu.RuID, "shingeki-no-kyojin-16498/shingeki-no-kyojin-season-2-25777", "атака титанов", 1, 1, "25777"},
		// Фильм у j10 — серия 0 в запросе плеера.
		{"фильм", jutsu.RuID, "shingeki-no-kyojin-16498/shingeki-no-kyojin-movie-1-guren-no-yumiya-23775", "багровые луки", 0, 1, "23775"},
		{"", jutsu.OrgID, "8223", "монолог", 1, 1, ""},
		// YummyAnime: «Тёмная луна» — CVH по MAL, Kodik и Alloha; фильм — Kodik /video/.
		{"", jutsu.YummyID, "23369", "тёмная луна кровавый алтарь", 1, 1, "59853"},
		{"фильм", jutsu.YummyID, "1463", "твоё имя", 0, 1, "32281"},
	}
	only := os.Getenv("KINO_LIVE_ONLY")
	for _, c := range cases {
		if only != "" && !strings.Contains(","+only+",", ","+c.id+",") {
			continue
		}
		t.Run(strings.TrimSuffix(c.id+"/"+c.name, "/"), func(t *testing.T) {
			p, err := jutsu.New(c.id, hc)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			d, err := p.Describe(ctx)
			if err != nil {
				t.Fatalf("describe: %v", err)
			}
			t.Logf("%s (%s) умеет %v", d.Name, d.ProviderID, d.Capabilities)

			ref := kernel.ProviderRef{ProviderID: c.id, ItemID: c.item}
			ti, err := p.Title(ctx, ref)
			if err != nil {
				t.Fatalf("title: %v", err)
			}
			t.Logf("тайтл: %q год=%d сезон=%d mal=%s вид=%s жанры=%v", ti.Title, ti.Year, ti.SeasonNo, ti.MAL, ti.Kind, ti.Genres)
			if c.mal != "" && ti.MAL != c.mal {
				t.Fatalf("номер MAL %q, ждали %q", ti.MAL, c.mal)
			}

			eps, err := p.Episodes(ctx, ref)
			if err != nil || len(eps) == 0 {
				t.Fatalf("серии: %d %v", len(eps), err)
			}
			t.Logf("серий: %d (первая %d, последняя %d)", len(eps), eps[0].EpisodeNo, eps[len(eps)-1].EpisodeNo)

			src, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: c.season, Episode: c.episode,
				Client: dp.ClientProfile{MaxHeight: 1080, SupportsHLS: true}})
			if errors.Is(err, kernel.ErrBusy) {
				t.Skipf("площадка занята (защита хостинга?): %v", err)
			}
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			u, _ := url.Parse(src.URL)
			t.Logf("поток: %s хост=%s origins=%v вариант=%s из %d, субтитров %d, срок через %s",
				src.Protocol, u.Host, src.AllowedOrigins, src.Variant, len(src.Variants), len(src.Subtitles),
				time.Until(src.ExpiresAt).Round(time.Minute))
			for _, v := range src.Variants {
				t.Logf("  вариант %-28s %s (%s)", v.ID, v.Title, v.Player)
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
			for k, v := range src.Headers {
				req.Header.Set(k, v)
			}
			resp, err := hc.Do(req)
			if err != nil {
				t.Fatalf("плейлист: %v", err)
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode != 200 || !strings.HasPrefix(string(body), "#EXTM3U") {
				t.Fatalf("плейлист HTTP %d: %.80q", resp.StatusCode, body)
			}

			if len(src.Segments) > 0 {
				t.Logf("разметка с потоком: %+v", src.Segments)
			}
			voices, err := p.Voices(ctx, ref, c.season, c.episode)
			if err != nil || len(voices) != len(src.Variants) {
				t.Fatalf("озвучки: %d (вариантов %d) %v", len(voices), len(src.Variants), err)
			}
			for _, v := range src.Variants {
				if !strings.HasPrefix(v.ID, "kodik:") {
					continue
				}
				segs, err := p.Segments(ctx, dp.ResolveRequest{Ref: ref, Season: c.season, Episode: c.episode, Variant: v.ID})
				t.Logf("разметка Kodik %s: %+v %v", v.Title, segs, err)
				break
			}

			// Явный выбор варианта другого плеера — ровно он или отказ.
			chosen := ""
			for _, v := range src.Variants {
				if v.ID == src.Variant {
					chosen = v.Player
				}
			}
			for _, v := range src.Variants {
				if v.Player == chosen {
					continue
				}
				alt, err := p.Resolve(ctx, dp.ResolveRequest{Ref: ref, Season: c.season, Episode: c.episode, Variant: v.ID,
					Client: dp.ClientProfile{MaxHeight: 720, SupportsHLS: true}})
				if err != nil {
					t.Logf("вариант %s не отдался: %v", v.ID, err)
					break
				}
				if alt.Variant != v.ID {
					t.Fatalf("просили %s, выдали %s", v.ID, alt.Variant)
				}
				au, _ := url.Parse(alt.URL)
				t.Logf("вариант %s (%s) -> %s", v.ID, v.Player, au.Host)
				break
			}

			found, err := p.Search(ctx, c.query, 3)
			if err != nil || len(found) == 0 {
				t.Fatalf("поиск: %v %d", err, len(found))
			}
			t.Logf("поиск %q: %q (%s)", c.query, found[0].Title, found[0].Ref.ItemID)
		})
	}
}

// TestLive_YummyWalk — обход каталога YummyAnime: начало полного (первые
// страницы) и свежие серии с главной.
func TestLive_YummyWalk(t *testing.T) {
	if os.Getenv("KINO_LIVE") == "" {
		t.Skip("живые тесты выключены; включить: KINO_LIVE=1")
	}
	hc := browserhttp.NewBrowserClient(nil)
	hc.Timeout = 60 * time.Second
	p, err := jutsu.New(jutsu.YummyID, hc)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	stop := errors.New("хватит")
	var n, movies, withMAL, withKP int
	err = p.ChangedSince(ctx, time.Time{}, func(ti dp.Title) error {
		n++
		if ti.Kind == "movie" {
			movies++
		}
		if ti.MAL != "" {
			withMAL++
		}
		if ti.Kinopoisk != "" {
			withKP++
		}
		if n >= 250 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) {
		t.Fatalf("полный обход: %d тайтлов, %v", n, err)
	}
	t.Logf("полный обход, первые %d: фильмов %d, с MAL %d, с Кинопоиском %d", n, movies, withMAL, withKP)

	var fresh []string
	if err := p.ChangedSince(ctx, time.Now().Add(-time.Hour), func(ti dp.Title) error {
		fresh = append(fresh, ti.Title)
		return nil
	}); err != nil {
		t.Fatalf("свежее: %v", err)
	}
	if len(fresh) == 0 {
		t.Fatal("на главной нет свежих тайтлов")
	}
	t.Logf("свежих: %d, например %q", len(fresh), fresh[0])
}
