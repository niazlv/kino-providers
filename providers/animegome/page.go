package animegome

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/niazleushkin/kino/internal/app/matching"
	"github.com/niazleushkin/kino/providers/embeds"
)

type titlePage struct {
	Slug      string // «princessa-shpionka-421» — адрес на площадке
	ID        string // «421» — номер для запросов плеера
	Title     string
	Season    int
	Original  string
	AltTitles []string
	Type      string // Сериал, Фильм, OVA, ONA, Спешл
	Movie     bool
	Episodes  int
	Status    string
	Year      int
	Genres    []string
	Poster    string
	Plot      string
	Minutes   int
}

var (
	ldRe       = regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`)
	synRe      = regexp.MustCompile(`(?s)class="entity__title-synonyms">(.*?)</ul>`)
	liTextRe   = regexp.MustCompile(`(?s)<li[^>]*>(.*?)</li>`)
	gridRe     = regexp.MustCompile(`(?s)<div class="g-col-5[^"]*text-body-tertiary[^"]*">\s*([^<]+?)\s*</div>\s*<div class="g-col-7[^"]*"[^>]*>(.*?)</div>`)
	yearRe     = regexp.MustCompile(`\b(19|20)\d{2}\b`)
	slugIDRe   = regexp.MustCompile(`^[a-z0-9-]*?-?(\d+)$`)
	hoursRe    = regexp.MustCompile(`(\d+)\s*час`)
	minutesRe  = regexp.MustCompile(`(\d+)\s*мин`)
	animeURLRe = regexp.MustCompile(`/anime/([a-z0-9-]+-\d+)`)
)

func parseTitlePage(slug, html string) (titlePage, bool) {
	p := titlePage{Slug: slug, ID: idOf(slug)}
	m := ldRe.FindStringSubmatch(html)
	if p.ID == "" || m == nil {
		return titlePage{}, false
	}
	var ld struct {
		Type          string          `json:"@type"`
		Name          string          `json:"name"`
		AlternateName json.RawMessage `json:"alternateName"`
		Image         string          `json:"image"`
		Description   string          `json:"description"`
		Genre         []string        `json:"genre"`
		DatePublished string          `json:"datePublished"`
		Episodes      int             `json:"numberOfEpisodes"`
	}
	if err := json.Unmarshal([]byte(m[1]), &ld); err != nil || ld.Name == "" {
		return titlePage{}, false
	}
	p.Title, p.Season = matching.SplitSeason(ld.Name)
	var alts []string
	var one string
	if json.Unmarshal(ld.AlternateName, &one) == nil && one != "" {
		alts = []string{one}
	} else {
		_ = json.Unmarshal(ld.AlternateName, &alts)
	}
	if len(alts) > 0 {
		p.Original = alts[0]
		p.AltTitles = alts[1:]
	}
	// У этой площадки маркер сезона чаще в оригинальном названии:
	// «One Punch Man 2nd Season» при русском «Ванпанчмен 2».
	if base, s := matching.SplitSeason(p.Original); s > 0 && p.Season == 0 {
		p.Season = s
		_ = base
	}
	if s := synRe.FindStringSubmatch(html); s != nil {
		for _, li := range liTextRe.FindAllStringSubmatch(s[1], -1) {
			if t := embeds.Text(li[1]); t != "" {
				p.AltTitles = append(p.AltTitles, t)
			}
		}
	}
	p.Movie = ld.Type == "Movie"
	p.Episodes = ld.Episodes
	p.Genres = ld.Genre
	p.Poster = ld.Image
	p.Plot = strings.TrimSpace(ld.Description)
	if y := yearRe.FindString(ld.DatePublished); y != "" {
		p.Year, _ = strconv.Atoi(y)
	}

	for _, g := range gridRe.FindAllStringSubmatch(html, -1) {
		val := embeds.Text(g[2])
		switch strings.TrimSpace(g[1]) {
		case "Тип":
			p.Type = val
		case "Статус":
			p.Status = val
		case "Эпизоды":
			if n, err := strconv.Atoi(strings.Fields(val + " 0")[0]); err == nil && p.Episodes == 0 {
				p.Episodes = n
			}
		case "Выпуск", "Сезон":
			if y := yearRe.FindString(val); y != "" && p.Year == 0 {
				p.Year, _ = strconv.Atoi(y)
			}
		case "Длительность":
			p.Minutes = minutes(val)
		}
	}
	if strings.EqualFold(p.Type, "Фильм") {
		p.Movie = true
	}
	return p, true
}

func minutes(s string) int {
	total := 0
	if m := hoursRe.FindStringSubmatch(s); m != nil {
		h, _ := strconv.Atoi(m[1])
		total += h * 60
	}
	if m := minutesRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		total += n
	}
	return total
}

// finished — тайтл вышел целиком: новых серий у него не будет.
func (p titlePage) finished() bool {
	return strings.EqualFold(p.Status, "Вышел")
}

// seasonNo — какой сезон произведения описывает страница: сериал без
// маркера — первый, фильм — ноль.
func (p titlePage) seasonNo() int {
	if p.Movie {
		return 0
	}
	if p.Season > 0 {
		return p.Season
	}
	return 1
}

func idOf(slug string) string {
	if m := slugIDRe.FindStringSubmatch(slug); m != nil {
		return m[1]
	}
	return ""
}

// ── плеер ────────────────────────────────────────────────────────────────

type episode struct {
	Number int
	ID     string
}

var (
	episodeDivRe = regexp.MustCompile(`(?s)<div[^>]*data-episode-number=[^>]*>`)
	totalRe      = regexp.MustCompile(`data-anime-player-episodes-total-value="(\d+)"`)
	buttonRe     = regexp.MustCompile(`(?s)<button[^>]*data-player=[^>]*>`)
	malInCVHRe   = regexp.MustCompile(`/cdn-iframe/(\d+)/`)
)

// parseEpisodes — серии из разметки плеера и сколько их всего.
func parseEpisodes(content string) ([]episode, int) {
	var out []episode
	for _, tag := range episodeDivRe.FindAllString(content, -1) {
		a := embeds.Attrs(tag)
		n, err := strconv.Atoi(a["data-episode-number"])
		if err != nil || n <= 0 || a["data-episode"] == "" {
			continue
		}
		out = append(out, episode{Number: n, ID: a["data-episode"]})
	}
	total := 0
	if m := totalRe.FindStringSubmatch(content); m != nil {
		total, _ = strconv.Atoi(m[1])
	}
	return out, total
}

// embed — кнопка плеера: чей плеер, какая озвучка, адрес iframe.
type embed struct {
	ProviderID  string // 1 Sibnet, 19 Kodik, 24 AniBoom, 26 CVH
	Provider    string
	Translation string
	Dubbing     string
	URL         string
}

func parseEmbeds(content string) []embed {
	var out []embed
	for _, tag := range buttonRe.FindAllString(content, -1) {
		a := embeds.Attrs(tag)
		tr := a["data-translation-id"]
		if tr == "" {
			tr = a["data-ptranslation"]
		}
		out = append(out, embed{
			ProviderID: a["data-provider"], Provider: a["data-provider-title"],
			Translation: tr, Dubbing: a["data-translation-title"], URL: a["data-player"],
		})
	}
	return out
}

// malOf — номер MyAnimeList из адреса плеера CVH: других внешних
// идентификаторов площадка не показывает.
func malOf(embeds []embed) string {
	for _, e := range embeds {
		if m := malInCVHRe.FindStringSubmatch(e.URL); m != nil {
			return m[1]
		}
	}
	return ""
}
