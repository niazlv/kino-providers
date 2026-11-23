package anilibria

import (
	"encoding/json"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/niazleushkin/kino/internal/app/matching"
	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

// release — релиз, как его отдают каталог, поиск и карточка. У каталога и
// поиска серий нет — только у карточки (/anime/releases/{id}).
type release struct {
	ID   int64 `json:"id"`
	Type struct {
		Value string `json:"value"` // TV, ONA, WEB, MOVIE, OVA, SPECIAL, OAD, DORAMA
	} `json:"type"`
	Year int `json:"year"`
	Name struct {
		Main        string `json:"main"`
		English     string `json:"english"`
		Alternative string `json:"alternative"`
	} `json:"name"`
	Alias  string `json:"alias"`
	Poster image  `json:"poster"`
	MAL    struct {
		ID int64 `json:"id"`
	} `json:"mal"`
	FreshAt        time.Time `json:"fresh_at"`
	CreatedAt      time.Time `json:"created_at"`
	IsOngoing      bool      `json:"is_ongoing"`
	IsInProduction bool      `json:"is_in_production"`
	Description    string    `json:"description"`
	EpisodesTotal  int       `json:"episodes_total"`
	AvgDuration    int       `json:"average_duration_of_episode"`
	Genres         []struct {
		Name string `json:"name"`
	} `json:"genres"`
	Episodes []episode `json:"episodes"`
}

// image — картинка: адреса от корня сайта, «/storage/...».
type image struct {
	Src       string `json:"src"`
	Preview   string `json:"preview"`
	Optimized struct {
		Src     string `json:"src"`
		Preview string `json:"preview"`
	} `json:"optimized"`
}

// best — лучший из адресов картинки: обычный, затем облегчённый.
func (i image) best() string {
	for _, s := range []string{i.Src, i.Optimized.Src, i.Preview, i.Optimized.Preview} {
		if s != "" {
			return s
		}
	}
	return ""
}

// episode — серия. Номер (ordinal) бывает дробным — «12.5», спешл между
// сериями; платформе такие не нужны, как и у Kodik.
type episode struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Ordinal  float64 `json:"ordinal"`
	Duration int     `json:"duration"`
	HLS480   string  `json:"hls_480"`
	HLS720   string  `json:"hls_720"`
	HLS1080  string  `json:"hls_1080"`
	Opening  marks   `json:"opening"`
	Ending   marks   `json:"ending"`
	Preview  image   `json:"preview"`
}

// marks — отрезок «от-до» в секундах; null — не размечено.
type marks struct {
	Start *float64 `json:"start"`
	Stop  *float64 `json:"stop"`
}

func (m marks) segment(kind dp.SegmentKind) (dp.Segment, bool) {
	if m.Start == nil || m.Stop == nil {
		return dp.Segment{}, false
	}
	s := dp.Segment{Kind: kind, StartMS: int64(*m.Start * 1000), EndMS: int64(*m.Stop * 1000)}
	return s, s.Valid()
}

// number — целый номер серии; дробный — не серия для платформы.
func (e episode) number() (int, bool) {
	if e.Ordinal < 1 || e.Ordinal != math.Trunc(e.Ordinal) {
		return 0, false
	}
	return int(e.Ordinal), true
}

// segments — разметка серии: Анилибрия размечает свой же файл, и она точна.
func (e episode) segments() []dp.Segment {
	var out []dp.Segment
	if s, ok := e.Opening.segment(dp.SegIntro); ok {
		out = append(out, s)
	}
	if s, ok := e.Ending.segment(dp.SegOutro); ok {
		out = append(out, s)
	}
	return out
}

// movie — фильм: одна серия без сезона. Фильм из нескольких частей
// (episodes_total > 1) площадка ведёт сериалом — так его и показываем.
func (r release) movie() bool {
	return r.Type.Value == "MOVIE" && r.EpisodesTotal <= 1 && len(r.Episodes) <= 1
}

// seasonNo — сезон из названия, как у остальных аниме-площадок: «2 сезон»,
// «2nd Season». Голое число («Фрирен 2») склейка решает сама, зная, какой
// сериал оно продолжает.
func (r release) seasonNo() int {
	if r.movie() {
		return 0
	}
	if _, s := matching.SplitSeason(r.Name.Main); s > 0 {
		return s
	}
	if _, s := matching.SplitSeason(r.Name.English); s > 0 {
		return s
	}
	return 1
}

func (r release) ref() kernel.ProviderRef {
	return kernel.ProviderRef{ProviderID: ProviderID, ItemID: itemID(r.ID)}
}

// toTitle — релиз как тайтл площадки. abs делает адрес картинки полным.
func (r release) toTitle(abs func(string) string) dp.Title {
	kind := "series"
	if r.movie() {
		kind = "movie"
	}
	main, _ := matching.SplitSeason(r.Name.Main)
	title := strings.TrimSpace(r.Name.Main)
	if r.Name.English != "" && !strings.EqualFold(r.Name.English, r.Name.Main) {
		title += " / " + r.Name.English
	}
	var alt []string
	if a := strings.TrimSpace(r.Name.Alternative); a != "" {
		alt = append(alt, a)
	}
	if main != "" && main != r.Name.Main {
		alt = append(alt, main)
	}
	genres := []string{"Аниме"}
	for _, g := range r.Genres {
		if g.Name != "" {
			genres = append(genres, g.Name)
		}
	}
	var mal string
	if r.MAL.ID > 0 {
		mal = itemID(r.MAL.ID)
	}
	return dp.Title{
		Ref:       r.ref(),
		Kind:      kind,
		MAL:       mal,
		Title:     title,
		Original:  r.Name.English,
		AltTitles: alt,
		SeasonNo:  r.seasonNo(),
		Year:      r.Year,
		Plot:      strings.TrimSpace(r.Description),
		Genres:    genres,
		Poster:    abs(r.Poster.best()),
		Finished:  !r.IsOngoing && !r.IsInProduction,
		UpdatedAt: r.FreshAt,
		CreatedAt: r.CreatedAt,
	}
}

// page — страница каталога.
type page struct {
	Data []release `json:"data"`
	Meta struct {
		Pagination struct {
			Total       int `json:"total"`
			CurrentPage int `json:"current_page"`
			TotalPages  int `json:"total_pages"`
		} `json:"pagination"`
	} `json:"meta"`
}

func parseRelease(body []byte) (release, error) {
	var r release
	if err := json.Unmarshal(body, &r); err != nil || r.ID == 0 {
		return release{}, errParse("релиз")
	}
	return r, nil
}

func parsePage(body []byte) (page, error) {
	var p page
	if err := json.Unmarshal(body, &p); err != nil {
		return page{}, errParse("каталог")
	}
	return p, nil
}

func parseSearch(body []byte) ([]release, error) {
	var out []release
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, errParse("поиск")
	}
	return out, nil
}

// absURL — адрес от корня сайта в полный; полный и пустой — как есть.
func absURL(origin, s string) string {
	if s == "" || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return s
	}
	if strings.HasPrefix(s, "//") {
		return "https:" + s
	}
	u, err := url.Parse(origin)
	if err != nil {
		return s
	}
	ref, err := url.Parse(s)
	if err != nil {
		return s
	}
	return u.ResolveReference(ref).String()
}
