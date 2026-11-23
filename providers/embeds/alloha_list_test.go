package embeds

import (
	"errors"
	"testing"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

func TestParseAllohaList(t *testing.T) {
	movies, more, err := ParseAllohaList(fixture(t, "alloha_list_movie.json"))
	if err != nil || !more || len(movies) != 2 {
		t.Fatalf("фильмы: %v more=%v n=%d", err, more, len(movies))
	}
	m := movies[0]
	want := time.Date(2026, 11, 15, 18, 19, 55, 0, allohaZone)
	if m.Category != AllohaMovie || m.Serial() || m.Anime() || !m.Date.Equal(want) ||
		m.Title.KP != "856339" || m.Title.IMDB != "tt3976144" || m.Title.TokenMovie == "" || m.Title.Year != 2015 {
		t.Fatalf("фильм: %+v", m)
	}
	// Дата — по Москве: 18:19 МСК = 15:19 UTC.
	if m.Date.UTC().Hour() != 15 {
		t.Fatalf("часовой пояс даты: %v", m.Date.UTC())
	}

	serials, _, err := ParseAllohaList(fixture(t, "alloha_list_serial.json"))
	if err != nil || len(serials) != 1 || !serials[0].Serial() || serials[0].Category != AllohaSerial ||
		len(serials[0].Title.Seasons[1].Episodes) == 0 {
		t.Fatalf("сериалы: %v %+v", err, serials)
	}

	anime, more, err := ParseAllohaList(fixture(t, "alloha_list_anime.json"))
	if err != nil || more || len(anime) != 2 {
		t.Fatalf("аниме: %v more=%v n=%d", err, more, len(anime))
	}
	// Жанр у аниме бывает «мультфильм, драма» или пустой — аниме оно по
	// категории.
	for _, a := range anime {
		if !a.Anime() || a.Serial() {
			t.Fatalf("аниме-фильм: %+v", a)
		}
	}
}

func TestParseAllohaLast(t *testing.T) {
	ups, more, err := ParseAllohaLast(fixture(t, "alloha_last.json"))
	if err != nil || !more || len(ups) != 10 {
		t.Fatalf("лента: %v more=%v n=%d", err, more, len(ups))
	}
	u := ups[0]
	if u.TokenMovie != "b1d779d76722db52b053a358db4fe4" || u.Season != 1 || u.Episode != 8 ||
		!u.Date.Equal(time.Date(2026, 11, 15, 22, 29, 46, 0, allohaZone)) {
		t.Fatalf("запись ленты: %+v", u)
	}
}

// API, не знающее списков, отвечает ошибкой или одним произведением — это
// «списков нет», а не пустой каталог.
func TestParseAllohaList_NotAList(t *testing.T) {
	for _, name := range []string{"alloha_api_notfound.json", "alloha_api_movie.json"} {
		_, _, err := ParseAllohaList([]byte(fixture(t, name)))
		if !errors.Is(err, kernel.ErrUnavailable) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	items, more, err := ParseAllohaList([]byte(`{"status":"success","data":[],"next_page":null,"prev_page":2400}`))
	if err != nil || more || len(items) != 0 {
		t.Fatalf("страница за краем: %v %v %d", err, more, len(items))
	}
}
