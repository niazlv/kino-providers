package jutsu

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	"github.com/niazleushkin/kino/providers/embeds"
)

const (
	yummyAPI  = "https://api.yani.tv"
	yummySite = "https://yummyani.me"
	// yummyCVHPub — номер площадки у CDNVideoHub. Его ставит посредник
	// ru.yummyani.me/iframeCVH.html (data-publisher-id, агрегатор «mali»,
	// номер тайтла — MAL; сверено 2026-11-15).
	yummyCVHPub = "745"
	// yummyPageSize — больше API не отдаёт за раз.
	yummyPageSize = 100
	// yummyFresh — сколько дней онгоинг из расписания считается свежим.
	yummyFresh = 14 * 24 * time.Hour
)

// yummy — YummyAnime (yummyani.me) через её открытый API api.yani.tv
// (сверено 2026-11-15, взамен jutsu-anime.ru: та закрылась на обслуживание).
//
// Это не клон jut.su, но плееры у неё те же, что у семейства: CVH по номеру
// MAL, Kodik и Alloha, — поэтому она живёт здесь, с общим резолвом. Каталог
// ~11 тыс. тайтлов, у каждого номера MAL и Кинопоиска; сезон — отдельный
// тайтл, как у остальных аниме-площадок.
//
// Видео тайтла API перечисляет все сразу: на каждую серию, озвучку и плеер
// — свой iframe. Плееру хватает одного iframe на серию: Kodik и Alloha сами
// показывают все озвучки, CVH отдаёт их плейлистом по MAL.
//
// API просит токен приложения в X-Application (yummyani.me/dev/applications)
// и разрешён только для личного пользования. Без токена он сейчас отвечает
// так же; токен задаётся YUMMY_APP_TOKEN.
type yummy struct {
	p     *Provider
	token string
	items *embeds.Cache[string, yummyItem]
	marks markers
	now   func() time.Time
}

// yummyItem — тайтл со страницы API вместе с его видео.
type yummyItem struct {
	pg     titlePage
	videos []yummyVideo
}

func newYummy(hc *http.Client, token string) *Provider {
	c := embeds.NewClient(hc, 300*time.Millisecond)
	p := newProvider(YummyID, "YummyAnime", yummySite, c)
	p.health = yummyAPI + "/anime/counts/types"
	p.eng = &yummy{p: p, token: strings.TrimSpace(token),
		items: embeds.NewCache[string, yummyItem](15*time.Minute, 2000), now: time.Now}
	return p
}

// NewYummy — площадка YummyAnime с токеном приложения (пусто — без него).
func NewYummy(hc *http.Client, token string) *Provider { return newYummy(hc, token) }

// yummyAnime — тайтл в ответах API: в списках без видео, жанров и прочих
// названий, на странице тайтла — со всем.
type yummyAnime struct {
	ID          int    `json:"anime_id"`
	URL         string `json:"anime_url"`
	Title       string `json:"title"`
	Year        int    `json:"year"`
	Description string `json:"description"`
	Poster      struct {
		Fullsize string `json:"fullsize"`
		Huge     string `json:"huge"`
		Big      string `json:"big"`
	} `json:"poster"`
	Type struct {
		Alias string `json:"alias"`
	} `json:"type"`
	Status struct {
		Alias string `json:"alias"`
	} `json:"anime_status"`
	Remote struct {
		MAL   int `json:"myanimelist_id"`
		Shiki int `json:"shikimori_id"`
		KP    int `json:"kp_id"`
	} `json:"remote_ids"`
	OtherTitles []string `json:"other_titles"`
	Genres      []struct {
		Title string `json:"title"`
	} `json:"genres"`
	Episodes struct {
		Aired int   `json:"aired"`
		Count int   `json:"count"`
		Prev  int64 `json:"prev_date"`
	} `json:"episodes"`
	Videos []yummyVideo `json:"videos"`
}

// yummyVideo — одна озвучка одной серии в одном плеере.
type yummyVideo struct {
	ID       int    `json:"video_id"`
	Number   string `json:"number"`
	Iframe   string `json:"iframe_url"`
	Duration int    `json:"duration"`
	Data     struct {
		Player  string `json:"player"`
		Dubbing string `json:"dubbing"`
	} `json:"data"`
}

// player — какой из разбираемых плееров отдаёт видео; пусто — чужой
// (Aksor и прочие).
func (v yummyVideo) player() string {
	s := strings.ToLower(v.Data.Player + " " + v.Iframe)
	switch {
	case strings.Contains(s, "kodik"):
		return "kodik"
	case strings.Contains(s, "alloha"):
		return "alloha"
	case strings.Contains(s, "cvh"):
		return "cvh"
	}
	return ""
}

// episode — номер серии; дробные («12.5») и диапазоны платформе не нужны.
func (v yummyVideo) episode() int {
	n, err := strconv.Atoi(strings.TrimSpace(v.Number))
	if err != nil || n < 1 {
		return 0
	}
	return n
}

func (y *yummy) get(ctx context.Context, path string, out any) error {
	hdr := map[string]string{"Accept": "application/json", "Lang": "ru"}
	if y.token != "" {
		hdr["X-Application"] = y.token
	}
	resp, err := y.p.c.Get(ctx, yummyAPI+path, hdr)
	if err != nil {
		return err
	}
	if resp.Status != 200 {
		return fmt.Errorf("yummyanime: %s HTTP %d: %w", strings.SplitN(path, "?", 2)[0], resp.Status, statusKind(resp.Status))
	}
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return fmt.Errorf("yummyanime: %s: ответ не JSON: %w", strings.SplitN(path, "?", 2)[0], kernel.ErrUnavailable)
	}
	return nil
}

func (y *yummy) item(ctx context.Context, id string) (yummyItem, error) {
	if it, ok := y.items.Get(id); ok {
		return it, nil
	}
	if _, err := strconv.Atoi(id); err != nil {
		return yummyItem{}, fmt.Errorf("yummyanime: номер %q не число: %w", id, kernel.ErrNotFound)
	}
	var r struct {
		Response yummyAnime `json:"response"`
	}
	if err := y.get(ctx, "/anime/"+id+"?need_videos=true", &r); err != nil {
		return yummyItem{}, err
	}
	if r.Response.ID == 0 {
		return yummyItem{}, fmt.Errorf("yummyanime: тайтл %s пуст: %w", id, kernel.ErrNotFound)
	}
	it := yummyItem{pg: yummyPage(r.Response), videos: r.Response.Videos}
	y.items.Put(id, it)
	return it, nil
}

func (y *yummy) page(ctx context.Context, id string) (titlePage, error) {
	it, err := y.item(ctx, id)
	return it.pg, err
}

// yummyPage — тайтл площадки из ответа API. Видео дают номера серий и
// точную длину каждой.
func yummyPage(a yummyAnime) titlePage {
	pg := titlePage{
		ID:    strconv.Itoa(a.ID),
		URL:   yummySite + "/catalog/item/" + a.URL,
		Year:  a.Year,
		Plot:  strings.TrimSpace(a.Description),
		Aired: a.Episodes.Aired,
		// «Вышел» — вышли все серии; у онгоинга и анонса — нет.
		Finished: a.Status.Alias == "released",
		Movie:    yummyMovie(a.Type.Alias),
	}
	pg.Title, pg.Season = splitSeason(a.Title)
	for _, p := range []string{a.Poster.Fullsize, a.Poster.Huge, a.Poster.Big} {
		if p != "" {
			pg.Poster = httpsURL(p)
			break
		}
	}
	if mal := a.Remote.MAL; mal > 0 {
		pg.MAL = strconv.Itoa(mal)
	} else if a.Remote.Shiki > 0 {
		pg.MAL = strconv.Itoa(a.Remote.Shiki)
	}
	if a.Remote.KP > 0 {
		pg.KP = strconv.Itoa(a.Remote.KP)
	}
	for _, t := range a.OtherTitles {
		if t = strings.TrimSpace(t); t == "" {
			continue
		}
		// Поле original у API — первоисточник («Манга», «Манхва»), а не
		// название. Оригинальным считается первое латиницей — ромадзи.
		if pg.Original == "" && latin(t) {
			pg.Original = t
			continue
		}
		pg.AltTitles = append(pg.AltTitles, t)
	}
	for _, g := range a.Genres {
		if g.Title != "" {
			pg.Genres = append(pg.Genres, g.Title)
		}
	}
	lens := map[int][]int{}
	for _, v := range a.Videos {
		if v.player() == "" {
			continue
		}
		n := v.episode()
		if n == 0 {
			continue
		}
		if pg.Movie {
			n = 1
		}
		lens[n] = append(lens[n], v.Duration)
	}
	if len(lens) > 0 {
		pg.EpisodeSecs = map[int]int{}
		for n, ds := range lens {
			pg.EpisodeNums = append(pg.EpisodeNums, n)
			if d := median(ds); d > 0 {
				pg.EpisodeSecs[n] = d
			}
		}
		sort.Ints(pg.EpisodeNums)
	}
	return pg
}

// yummyMovie — вид площадки значит фильм. ONA, OVA и спешлы — сериалы, как
// у остальных аниме-площадок, даже из одной серии.
func yummyMovie(alias string) bool {
	switch alias {
	case "movie", "short-movie", "shortfilm":
		return true
	}
	return false
}

// latin — название латиницей (ромадзи, английское): букв других письменностей нет.
func latin(s string) bool {
	letters := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			if !unicode.Is(unicode.Latin, r) {
				return false
			}
			letters++
		}
	}
	return letters > 0
}

// median — длина серии по её видео: озвучки одной серии расходятся на
// секунды, а заставка иной студии — на минуту.
func median(xs []int) int {
	var v []int
	for _, x := range xs {
		if x > 0 {
			v = append(v, x)
		}
	}
	if len(v) == 0 {
		return 0
	}
	sort.Ints(v)
	return v[len(v)/2]
}

func (y *yummy) players(ctx context.Context, pg titlePage, episode int) (players, error) {
	it, err := y.item(ctx, pg.ID)
	if err != nil {
		return players{}, err
	}
	return yummyPlayers(it, episode), nil
}

// yummyPlayers — по одному iframe каждого плеера на серию. У фильма серия
// одна, какой бы номер ни спросили.
func yummyPlayers(it yummyItem, episode int) players {
	out := players{Referer: yummySite + "/"}
	for _, v := range it.videos {
		n := v.episode()
		if it.pg.Movie {
			n, episode = 1, 1
		}
		if n != episode {
			continue
		}
		switch v.player() {
		case "cvh":
			if it.pg.MAL != "" {
				out.MAL, out.CVHPub = it.pg.MAL, yummyCVHPub
			}
		case "kodik":
			if out.Kodik == "" {
				out.Kodik = yummyKodik(v.Iframe)
			}
		case "alloha":
			if out.Alloha == "" {
				out.Alloha = httpsURL(v.Iframe)
			}
		}
	}
	return out
}

// yummyKodik — iframe Kodik со всеми озвучками: площадка прячет
// переключатель (translations=false) и ставит в iframe одну, а резолв
// выбирает озвучку сам.
func yummyKodik(iframe string) string {
	u, err := url.Parse(httpsURL(iframe))
	if err != nil {
		return httpsURL(iframe)
	}
	q := u.Query()
	q.Del("translations")
	u.RawQuery = q.Encode()
	return u.String()
}

// walk: полный обход — весь каталог страницами по номеру; иначе — тайтлы,
// у которых на главной вышло новое видео или по расписанию недавно вышла
// серия.
func (y *yummy) walk(ctx context.Context, full bool, fn func(titlePage) error) error {
	if !full {
		fresh, err := y.fresh(ctx)
		if err != nil {
			return err
		}
		ids := y.marks.changed(fresh)
		for _, id := range ids {
			// Свежая серия — повод перечитать и сохранённый тайтл.
			y.items.Delete(id)
		}
		return walkIDs(ctx, ids, y.page, fn)
	}
	for offset := 0; ; offset += yummyPageSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		var r struct {
			Response []yummyAnime `json:"response"`
		}
		q := url.Values{"sort": {"id"}, "sort_forward": {"true"},
			"limit": {strconv.Itoa(yummyPageSize)}, "offset": {strconv.Itoa(offset)},
			// Анонсы не берутся: смотреть там нечего.
			"status": {"released", "ongoing"}}
		if err := y.get(ctx, "/anime?"+q.Encode(), &r); err != nil {
			return err
		}
		for _, a := range r.Response {
			if err := fn(yummyPage(a)); err != nil {
				return err
			}
		}
		if len(r.Response) < yummyPageSize {
			return nil
		}
	}
}

// yummyFeed — главная: последние видео и расписание онгоингов.
type yummyFeed struct {
	Response struct {
		NewVideos []struct {
			AnimeID int `json:"anime_id"`
			VideoID int `json:"video_id"`
		} `json:"new_videos"`
		Schedule []struct {
			AnimeID  int `json:"anime_id"`
			Episodes struct {
				Aired int   `json:"aired"`
				Prev  int64 `json:"prev_date"`
			} `json:"episodes"`
		} `json:"schedule"`
	} `json:"response"`
}

func (y *yummy) fresh(ctx context.Context) ([]listed, error) {
	var f yummyFeed
	if err := y.get(ctx, "/feed", &f); err != nil {
		return nil, err
	}
	return parseYummyFeed(f, y.now()), nil
}

// parseYummyFeed — тайтлы с отметкой последнего видео. Из расписания —
// только онгоинги с серией за последние две недели: в нём три сотни
// тайтлов, и после перезапуска все они были бы «новыми».
func parseYummyFeed(f yummyFeed, now time.Time) []listed {
	var out []listed
	for _, v := range f.Response.NewVideos {
		if v.AnimeID > 0 {
			out = append(out, listed{ID: strconv.Itoa(v.AnimeID), Marker: "v" + strconv.Itoa(v.VideoID)})
		}
	}
	for _, s := range f.Response.Schedule {
		e := s.Episodes
		if s.AnimeID <= 0 || e.Aired == 0 || now.Sub(time.Unix(e.Prev, 0)) > yummyFresh {
			continue
		}
		out = append(out, listed{ID: strconv.Itoa(s.AnimeID), Marker: strconv.Itoa(e.Aired) + "/" + strconv.FormatInt(e.Prev, 10)})
	}
	return out
}

func (y *yummy) search(ctx context.Context, query string, limit int) ([]titlePage, error) {
	var r struct {
		Response []yummyAnime `json:"response"`
	}
	q := url.Values{"q": {query}, "limit": {strconv.Itoa(limit)}}
	if err := y.get(ctx, "/anime?"+q.Encode(), &r); err != nil {
		return nil, err
	}
	out := make([]titlePage, 0, len(r.Response))
	for _, a := range r.Response {
		if a.Status.Alias == "announcement" || a.Status.Alias == "announce" {
			continue
		}
		out = append(out, yummyPage(a))
	}
	return out, nil
}
