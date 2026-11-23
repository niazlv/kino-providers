package filmix

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

// post — карточка произведения в API приложения: /api/v2/post/{id}.
type post struct {
	ID          int             `json:"id"`
	Title       string          `json:"title"`
	Original    string          `json:"original_title"`
	Year        int             `json:"year"`
	Duration    int             `json:"duration"` // минут: у фильма — весь, у сериала — серия
	Poster      string          `json:"poster"`
	Story       string          `json:"short_story"`
	SerialStats json.RawMessage `json:"serial_stats"`
	Links       struct {
		Movie    json.RawMessage `json:"movie"`
		Playlist json.RawMessage `json:"playlist"`
	} `json:"player_links"`

	// Разобранное из Links.
	movie  []file
	series map[int]map[int][]file // сезон → серия → файлы по озвучкам
	order  []string               // озвучки в порядке площадки
}

// hit — строка поиска: /api/v2/search?story=…
type hit struct {
	ID       int    `json:"id"`
	Title    string `json:"title"`
	Original string `json:"original_title"`
	Year     int    `json:"year"`
}

// file — фильм или серия в одной озвучке: шаблон адреса с %s на месте
// качества и сами качества.
type file struct {
	Voice     string
	Link      string
	Qualities []int
}

func (f file) url(q int) string { return strings.Replace(f.Link, "%s", strconv.Itoa(q), 1) }

// hevc — файл в HEVC или HDR: такие у Filmix лежат отдельной озвучкой
// («Дубляж [HDR10+, 4K, +UA]», «HEVC 4К AC3») и браузер без HEVC их не
// сыграет.
func (f file) hevc() bool {
	l := strings.ToLower(f.Link)
	return strings.Contains(l, "/hevc/") || strings.Contains(l, "hdr")
}

// Serial — сериал ли: у сериала плейлист, у фильма — файлы.
func (p *post) Serial() bool {
	return len(p.series) > 0 || (len(p.movie) == 0 && hasStats(p.SerialStats))
}

func hasStats(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null"
}

// movieTplRe — качества в адресе фильма: «…_[2160,1440,1080,720,480,].mp4».
var movieTplRe = regexp.MustCompile(`_\[([0-9,]*)\]\.mp4`)

func parsePost(body []byte) (*post, error) {
	var p post
	if err := json.Unmarshal(body, &p); err != nil || p.ID == 0 {
		return nil, fmt.Errorf("filmix: карточка не разобрана: %w", kernel.ErrUnavailable)
	}
	seenVoice := map[string]bool{}
	addVoice := func(v string) {
		if !seenVoice[v] {
			seenVoice[v] = true
			p.order = append(p.order, v)
		}
	}
	var movies []struct {
		Translation string `json:"translation"`
		Link        string `json:"link"`
	}
	if json.Unmarshal(p.Links.Movie, &movies) == nil {
		for _, m := range movies {
			mm := movieTplRe.FindStringSubmatch(m.Link)
			if mm == nil || blocked(m.Translation) {
				continue
			}
			f := file{Voice: m.Translation, Link: movieTplRe.ReplaceAllString(m.Link, "_%s.mp4")}
			for _, q := range strings.Split(mm[1], ",") {
				if n, err := strconv.Atoi(q); err == nil && n > 0 {
					f.Qualities = append(f.Qualities, n)
				}
			}
			p.movie = append(p.movie, f)
			addVoice(f.Voice)
		}
	}
	seasons, _ := orderedObject(p.Links.Playlist)
	for _, s := range seasons {
		sn, err := strconv.Atoi(s.key)
		if err != nil {
			continue
		}
		if sn <= 0 {
			// «-1» — сериал без сезонов: один сезон.
			sn = 1
		}
		voices, _ := orderedObject(s.val)
		for _, v := range voices {
			if blocked(v.key) {
				continue
			}
			for en, e := range episodesOf(v.val) {
				if e.Link == "" || en <= 0 {
					continue
				}
				if p.series == nil {
					p.series = map[int]map[int][]file{}
				}
				if p.series[sn] == nil {
					p.series[sn] = map[int][]file{}
				}
				p.series[sn][en] = append(p.series[sn][en], file{Voice: v.key, Link: e.Link, Qualities: e.Qualities})
				addVoice(v.key)
			}
		}
	}
	return &p, nil
}

type episodeRaw struct {
	Link      string `json:"link"`
	Qualities []int  `json:"qualities"`
}

// episodesOf — серии озвучки: объектом по номерам или списком по порядку.
func episodesOf(raw json.RawMessage) map[int]episodeRaw {
	out := map[int]episodeRaw{}
	var byNo map[string]episodeRaw
	if json.Unmarshal(raw, &byNo) == nil {
		for k, e := range byNo {
			if n, err := strconv.Atoi(k); err == nil {
				out[n] = e
			}
		}
		return out
	}
	var list []episodeRaw
	if json.Unmarshal(raw, &list) == nil {
		for i, e := range list {
			out[i+1] = e
		}
	}
	return out
}

// blocked — «Заблокировано правообладателем»: файла нет.
func blocked(voice string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(voice)), "заблокировано")
}

type kv struct {
	key string
	val json.RawMessage
}

// orderedObject — поля JSON-объекта в порядке ответа: по нему площадка
// ставит озвучки, и первая — та, что она считает основной. Пустой список
// («[]» вместо «{}») — пустой объект.
func orderedObject(raw json.RawMessage) ([]kv, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, nil
	}
	var out []kv
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return out, err
		}
		key, _ := kt.(string)
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return out, err
		}
		out = append(out, kv{key, val})
	}
	return out, nil
}
