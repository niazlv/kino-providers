package embeds

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

// Каталог балансера целиком — списки API, сверенные 2026-11-15:
//
//   - ?list=movie|serial|anime|anime-serial|tv-show&page=N — по 30
//     произведений в том же виде, что и ответ на один номер, плюс категория
//     и дата («date», московское время). Свежие — первыми: порядок по
//     появлению у балансера, внутри дня не строгий. Неизвестное имя списка
//     API молча отдаёт фильмы. Объём на эту дату: фильмов ~2255 страниц,
//     сериалов ~641, аниме 18, аниме-сериалов 91, ТВ-шоу < 80;
//   - ?last=1&page=N — лента свежих серий: запись на каждую озвучку
//     серии, свежие первыми, ~15 страниц в сутки. Произведения в ней
//     урезанные (без сезонов и описания) — только чтобы знать, что
//     перечитать.
//
// За краем списка — пустая страница без next_page.

// AllohaLists — все списки каталога балансера.
var AllohaLists = []string{"movie", "serial", "anime", "anime-serial", "tv-show"}

// Категории балансера (category_id).
const (
	AllohaMovie       = 1
	AllohaSerial      = 2
	AllohaAnime       = 3
	AllohaAnimeSerial = 4
	AllohaTVShow      = 5
)

// allohaZone — время в датах API: Москва, без перехода на летнее время с
// 2014 года. Базы часовых поясов в образе может не быть, поэтому смещение
// задано числом.
var allohaZone = time.FixedZone("MSK", 3*60*60)

// AllohaListed — произведение из списка: оно само, его категория и когда
// оно появилось у балансера (или обновилось — различить нельзя).
type AllohaListed struct {
	Title    AllohaTitle
	Category int
	Date     time.Time
}

// Serial — сериал по категории. Сезонов у сериала без вышедших серий ещё
// нет, и AllohaTitle.Serial() назвал бы его фильмом.
func (l AllohaListed) Serial() bool {
	switch l.Category {
	case AllohaSerial, AllohaAnimeSerial, AllohaTVShow:
		return true
	}
	return l.Title.Serial()
}

// Anime — аниме по категории: жанра «аниме» у части таких произведений нет
// («мультфильм, драма» или пусто).
func (l AllohaListed) Anime() bool {
	return l.Category == AllohaAnime || l.Category == AllohaAnimeSerial
}

// AllohaUpdate — запись ленты свежих серий.
type AllohaUpdate struct {
	TokenMovie string
	Season     int
	Episode    int
	Date       time.Time
}

// List — страница списка каталога. more — есть ли следующая.
func (a *Alloha) List(ctx context.Context, list string, page int) (items []AllohaListed, more bool, err error) {
	body, err := a.page(ctx, url.Values{"list": {list}, "page": {strconv.Itoa(page)}})
	if err != nil {
		return nil, false, err
	}
	return ParseAllohaList(body)
}

// Last — страница ленты свежих серий. more — есть ли следующая.
func (a *Alloha) Last(ctx context.Context, page int) (items []AllohaUpdate, more bool, err error) {
	body, err := a.page(ctx, url.Values{"last": {"1"}, "page": {strconv.Itoa(page)}})
	if err != nil {
		return nil, false, err
	}
	return ParseAllohaLast(body)
}

func (a *Alloha) page(ctx context.Context, q url.Values) ([]byte, error) {
	token := a.Token()
	if token == "" {
		return nil, fmt.Errorf("alloha: нет токена: %w", kernel.ErrUnavailable)
	}
	q.Set("token", token)
	resp, err := a.c.Get(ctx, a.api+"/?"+q.Encode(), map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	if resp.Status != 200 {
		return nil, statusErr("alloha: api", resp.Status)
	}
	return resp.Body, nil
}

type allohaPage struct {
	Status    string            `json:"status"`
	ErrorInfo string            `json:"error_info"`
	Data      []json.RawMessage `json:"data"`
	NextPage  json.RawMessage   `json:"next_page"`
}

func parseAllohaPage(body []byte) (allohaPage, bool, error) {
	var pg allohaPage
	if err := json.Unmarshal(body, &pg); err != nil {
		// Ответ на один номер (data — объект) сюда тоже попадает: так
		// отвечает API, которое списков не знает.
		return pg, false, fmt.Errorf("alloha: список не разобран: %w", kernel.ErrUnavailable)
	}
	if pg.Status != "success" {
		return pg, false, fmt.Errorf("alloha: список: %s: %w", pg.ErrorInfo, kernel.ErrUnavailable)
	}
	next := strings.Trim(string(pg.NextPage), `"`)
	return pg, next != "" && next != "null" && next != "0", nil
}

// ParseAllohaList разбирает страницу списка. Битое произведение
// пропускается, а не роняет страницу.
func ParseAllohaList(body []byte) ([]AllohaListed, bool, error) {
	pg, more, err := parseAllohaPage(body)
	if err != nil {
		return nil, false, err
	}
	out := make([]AllohaListed, 0, len(pg.Data))
	for _, raw := range pg.Data {
		var meta struct {
			Category json.RawMessage `json:"category_id"`
			Date     string          `json:"date"`
		}
		if json.Unmarshal(raw, &meta) != nil {
			continue
		}
		// Произведение в списке — то же, что ответ на один номер: разбор
		// один, чтобы списки и досбор не расходились в мелочах.
		one, _ := json.Marshal(struct {
			Status string          `json:"status"`
			Data   json.RawMessage `json:"data"`
		}{"success", raw})
		t, err := ParseAllohaTitle(one)
		if err != nil {
			continue
		}
		cat, _ := strconv.Atoi(jsonScalar(meta.Category))
		out = append(out, AllohaListed{Title: t, Category: cat, Date: allohaDate(meta.Date)})
	}
	return out, more, nil
}

// ParseAllohaLast разбирает страницу ленты свежих серий.
func ParseAllohaLast(body []byte) ([]AllohaUpdate, bool, error) {
	pg, more, err := parseAllohaPage(body)
	if err != nil {
		return nil, false, err
	}
	out := make([]AllohaUpdate, 0, len(pg.Data))
	for _, raw := range pg.Data {
		var e struct {
			TokenMovie string          `json:"token_movie"`
			Season     json.RawMessage `json:"season"`
			Episode    json.RawMessage `json:"episode"`
			Date       string          `json:"date"`
		}
		if json.Unmarshal(raw, &e) != nil || e.TokenMovie == "" {
			continue
		}
		u := AllohaUpdate{TokenMovie: e.TokenMovie, Date: allohaDate(e.Date)}
		u.Season, _ = strconv.Atoi(jsonScalar(e.Season))
		u.Episode, _ = strconv.Atoi(jsonScalar(e.Episode))
		out = append(out, u)
	}
	return out, more, nil
}

// allohaDate — «2026-11-15 18:19:55» по Москве; не разобрано — ноль.
func allohaDate(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(s), allohaZone)
	if err != nil {
		return time.Time{}
	}
	return t
}
