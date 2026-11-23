package jutsu

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/niazleushkin/kino/internal/app/matching"
)

var (
	parenSeasonRe = regexp.MustCompile(`(?i)\s*\((\d{1,2})(?:-?(?:й|ой|ий))?\s+сезон\)\s*$`)
	yearRe        = regexp.MustCompile(`\b(19[5-9]\d|20\d{2})\b`)
	numRe         = regexp.MustCompile(`\d+`)
	hoursRe       = regexp.MustCompile(`(\d+)\s*час`)
	minutesRe     = regexp.MustCompile(`(\d+)\s*мин`)
)

// splitSeason отделяет маркер сезона. Сверх общих форм площадки семейства
// пишут его в скобках: «Монолог фармацевта (3 сезон)».
func splitSeason(name string) (string, int) {
	name = strings.TrimSpace(name)
	if m := parenSeasonRe.FindStringSubmatchIndex(name); m != nil {
		n, _ := strconv.Atoi(name[m[2]:m[3]])
		return strings.TrimSpace(name[:m[0]]), n
	}
	return matching.SplitSeason(name)
}

// yearOf — первый год в строке: «Онгоинг с 9 января 2026 г.», «Осень 2010».
func yearOf(s string) int {
	if m := yearRe.FindString(s); m != "" {
		y, _ := strconv.Atoi(m)
		return y
	}
	return 0
}

// firstNum — первое число в строке; 0 — нет.
func firstNum(s string) int {
	if m := numRe.FindString(s); m != "" {
		n, _ := strconv.Atoi(m)
		return n
	}
	return 0
}

// minutes — «1 час 56 мин.», «22 мин.» в минутах.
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

// absolute — ссылка со страницы площадки полным адресом.
func absolute(base, ref string) string {
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	b, err := url.Parse(base + "/")
	if err != nil {
		return ""
	}
	return b.ResolveReference(u).String()
}

// httpsURL — адрес без схемы («//kodikplayer.com/...») полным.
func httpsURL(u string) string {
	if strings.HasPrefix(u, "//") {
		return "https:" + u
	}
	return u
}

// movieMarkRe — признак фильма в названии: «… Фильм», «Movie», «Gekijouban».
var movieMarkRe = regexp.MustCompile(`(?i)(фильм|\bmovie\b|gekijou?ban|the movie)`)

// movieByName — по названиям видно, что это фильм. Нужен там, где площадка
// вид не пишет: одиночное видео у Kodik (/video/) — это и фильм, и ONA или
// спешл в одну серию, а их другие площадки держат сериалами, и склейка,
// требующая одного вида, завела бы дубль.
func movieByName(names ...string) bool {
	for _, n := range names {
		if movieMarkRe.MatchString(n) {
			return true
		}
	}
	return false
}

// splitList — «A, B, C» без пустых.
func splitList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(x), ".")); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// finishedStatus — статус площадки значит «вышел целиком».
func finishedStatus(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "вышел") || strings.Contains(s, "завершён") || strings.Contains(s, "завершен")
}
