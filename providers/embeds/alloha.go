package embeds

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

// Alloha — балансер Alloha: каталог по номерам Кинопоиска и IMDb и плеер,
// который отдаёт HLS. Его встраивают сайты «ЛордФильм», и у площадки
// своего видео нет — только iframe этого плеера.
//
// Устройство, сверенное 2026-09-22:
//   - API (api.alloha.tv) по токену партнёра отвечает на kp, imdb, tmdb,
//     token_movie и name одним произведением: названия, номера, постер,
//     сезоны → серии → озвучки у сериала, озвучки у фильма;
//   - плеер — страница по адресу из API (домен меняется, в коде его нет);
//     на ней список файлов (fileList: сезон → серия → озвучка → номер
//     файла) и одноразовая подпись в meta viewporti;
//   - ссылки даёт POST /bnsi/movies/{файл} с заголовком Borth:
//     «отпечаток|перестановка подписи». Перестановка — три перетасовки
//     символов без секрета (см. AllohaUnscramble), отпечаток — sha256
//     браузера, сервер его не проверяет. Подпись одноразовая: повтор — 404,
//     поэтому страница плеера берётся заново на каждый резолв;
//   - ответ — дорожки звука отдельными потоками, у каждой свой мастер на
//     качество (vkvideo.cloud, fMP4, H.264 до 1080p, выше — AV1), плюс
//     субтитры VTT отдельными файлами. CDN требует Origin плеера, к адресу
//     и браузеру ссылка не привязана.
type Alloha struct {
	c   *Client
	api string

	mu    sync.RWMutex
	token string
}

// NewAlloha: token — токен партнёра (сайта), api — адрес API; пусто —
// api.alloha.tv.
func NewAlloha(c *Client, api, token string) *Alloha {
	if api == "" {
		api = "https://api.alloha.tv"
	}
	return &Alloha{c: c, api: strings.TrimRight(api, "/"), token: token}
}

// Token — токен партнёра, которым спрашивается API.
func (a *Alloha) Token() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.token
}

// SetToken меняет токен: сайт может выпустить новый, и площадка берёт его
// со своей страницы.
func (a *Alloha) SetToken(t string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.token = t
}

// AllohaTitle — произведение в API балансера.
type AllohaTitle struct {
	Name        string
	Original    string
	Alternative []string
	Year        int
	KP          string
	IMDB        string
	TMDB        string
	TokenMovie  string
	Genres      []string
	// Countries — страны производства одной строкой «Корея Южная, США»,
	// разведённой по списку. Вид произведения («дорама») без них не
	// определить: жанра «дорама» у балансера нет.
	Countries   []string
	Poster      string
	Description string
	// Minutes — длительность фильма или серии.
	Minutes int
	Iframe  string
	// Seasons — у сериала; у фильма пусто.
	Seasons map[int]AllohaSeason
	// Translations — озвучки фильма (у сериала они по сериям).
	Translations []AllohaTranslation
}

// Serial — сериал ли это. Категории API (1 — фильм, 2 — сериал, дальше
// мультфильмы и аниме обоих видов) надёжнее не разбирать: сезоны есть
// только у сериалов.
func (t AllohaTitle) Serial() bool { return len(t.Seasons) > 0 }

// AllohaSeason — сезон сериала.
type AllohaSeason struct {
	Iframe   string
	Episodes map[int]AllohaEpisode
}

// AllohaEpisode — серия.
type AllohaEpisode struct {
	Iframe       string
	Translations []AllohaTranslation
}

// AllohaTranslation — озвучка в API.
type AllohaTranslation struct {
	ID     string
	Name   string
	Iframe string
}

// Lookup спрашивает API одним ключом: kp, imdb, tmdb, token_movie или
// name. Нет такого — ErrNotFound.
func (a *Alloha) Lookup(ctx context.Context, key, value string) (AllohaTitle, error) {
	token := a.Token()
	if token == "" {
		return AllohaTitle{}, fmt.Errorf("alloha: нет токена: %w", kernel.ErrUnavailable)
	}
	q := url.Values{"token": {token}, key: {value}}
	resp, err := a.c.Get(ctx, a.api+"/?"+q.Encode(), map[string]string{"Accept": "application/json"})
	if err != nil {
		return AllohaTitle{}, err
	}
	if resp.Status != 200 {
		return AllohaTitle{}, statusErr("alloha: api", resp.Status)
	}
	return ParseAllohaTitle(resp.Body)
}

// ParseAllohaTitle разбирает ответ API. Номера приходят то числом, то
// строкой, то null.
func ParseAllohaTitle(body []byte) (AllohaTitle, error) {
	var raw struct {
		Status    string `json:"status"`
		ErrorInfo string `json:"error_info"`
		Data      struct {
			Name        string          `json:"name"`
			Original    string          `json:"original_name"`
			Alternative string          `json:"alternative_name"`
			Year        json.RawMessage `json:"year"`
			KP          json.RawMessage `json:"id_kp"`
			IMDB        json.RawMessage `json:"id_imdb"`
			TMDB        json.RawMessage `json:"id_tmdb"`
			TokenMovie  string          `json:"token_movie"`
			Genre       string          `json:"genre"`
			Country     string          `json:"country"`
			Poster      string          `json:"poster"`
			Description string          `json:"description"`
			Time        string          `json:"time"`
			Iframe      string          `json:"iframe"`
			// Пустые списки PHP отдаёт как [], а не {}: сезоны, серии и
			// озвучки разбираются отдельно и терпят оба вида.
			Seasons      json.RawMessage `json:"seasons"`
			Translations json.RawMessage `json:"translation_iframe"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return AllohaTitle{}, fmt.Errorf("alloha: ответ API не разобран: %w", kernel.ErrUnavailable)
	}
	if raw.Status != "success" {
		// «not movie» — такого произведения у балансера нет.
		return AllohaTitle{}, fmt.Errorf("alloha: %s: %w", raw.ErrorInfo, kernel.ErrNotFound)
	}
	d := raw.Data
	if d.TokenMovie == "" {
		return AllohaTitle{}, fmt.Errorf("alloha: ответ без token_movie: %w", kernel.ErrUnavailable)
	}
	out := AllohaTitle{
		Name:        strings.TrimSpace(d.Name),
		Original:    strings.TrimSpace(d.Original),
		KP:          jsonScalar(d.KP),
		IMDB:        jsonScalar(d.IMDB),
		TMDB:        jsonScalar(d.TMDB),
		TokenMovie:  d.TokenMovie,
		Poster:      d.Poster,
		Description: strings.TrimSpace(d.Description),
		Minutes:     allohaMinutes(d.Time),
		Iframe:      d.Iframe,
	}
	out.Year, _ = strconv.Atoi(jsonScalar(d.Year))
	if out.KP == "0" {
		out.KP = ""
	}
	if out.TMDB == "0" {
		out.TMDB = ""
	}
	for _, s := range strings.Split(d.Alternative, " / ") {
		if s = strings.TrimSpace(s); s != "" {
			out.Alternative = append(out.Alternative, s)
		}
	}
	for _, g := range strings.Split(d.Genre, ",") {
		if g = strings.TrimSpace(g); g != "" {
			out.Genres = append(out.Genres, capitalize(g))
		}
	}
	for _, c := range strings.Split(d.Country, ",") {
		if c = strings.TrimSpace(c); c != "" {
			out.Countries = append(out.Countries, c)
		}
	}
	for sk, sraw := range jsonEntries(d.Seasons) {
		sn, err := strconv.Atoi(sk)
		if err != nil || sn < 0 {
			continue
		}
		var s struct {
			Iframe   string          `json:"iframe"`
			Episodes json.RawMessage `json:"episodes"`
		}
		_ = json.Unmarshal(sraw, &s)
		season := AllohaSeason{Iframe: s.Iframe, Episodes: map[int]AllohaEpisode{}}
		for ek, eraw := range jsonEntries(s.Episodes) {
			en, err := strconv.Atoi(ek)
			if err != nil || en <= 0 {
				continue
			}
			var e struct {
				Iframe      string          `json:"iframe"`
				Translation json.RawMessage `json:"translation"`
			}
			_ = json.Unmarshal(eraw, &e)
			season.Episodes[en] = AllohaEpisode{Iframe: e.Iframe, Translations: allohaTranslations(e.Translation)}
		}
		if len(season.Episodes) == 0 {
			continue
		}
		if out.Seasons == nil {
			out.Seasons = map[int]AllohaSeason{}
		}
		out.Seasons[sn] = season
	}
	out.Translations = allohaTranslations(d.Translations)
	return out, nil
}

// allohaTrRaw — озвучка в API: у сериала подпись в translation, у
// фильма — в name.
type allohaTrRaw struct {
	Name        string `json:"name"`
	Translation string `json:"translation"`
	Iframe      string `json:"iframe"`
}

func allohaTranslations(raw json.RawMessage) []AllohaTranslation {
	var m map[string]allohaTrRaw
	_ = json.Unmarshal(raw, &m)
	out := make([]AllohaTranslation, 0, len(m))
	for id, t := range m {
		name := t.Translation
		if name == "" {
			name = t.Name
		}
		out = append(out, AllohaTranslation{ID: id, Name: strings.TrimSpace(name), Iframe: t.Iframe})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// allohaMinutes — «02:16» в минутах.
func allohaMinutes(s string) int {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok {
		return 0
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil {
		return 0
	}
	return hh*60 + mm
}

func capitalize(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// AllohaPlayer — разобранная страница плеера.
type AllohaPlayer struct {
	URL    string
	Origin string
	// Token — токен партнёра, который плеер шлёт в /bnsi.
	Token string
	// Sign — подпись из meta viewporti, ещё не переставленная.
	Sign string
	// Kind — serial | movie | trailer.
	Kind   string
	Active AllohaFile
	// Files — все файлы страницы: у сериала — все серии сезона во всех
	// озвучках, у фильма — все озвучки.
	Files []AllohaFile
}

// AllohaFile — файл плеера: серия или фильм в одной озвучке.
type AllohaFile struct {
	ID string
	// BaseID — файл, чьи дорожки на самом деле играют: «Украинский» и
	// «Субтитры» у фильма — это дорожки файла дубляжа.
	BaseID        string
	Season        int
	Episode       int
	TranslationID string
	Translation   string
	Quality       string
	DirectorsCut  bool
}

var (
	allohaSignRe     = regexp.MustCompile(`<meta name="viewporti" content="([^"]+)"`)
	allohaFileListRe = regexp.MustCompile(`const fileList = JSON\.parse\('(.*?)'\);`)
	allohaUserRe     = regexp.MustCompile(`(?s)const userParam = \{.*?\btoken: '([^']+)'`)
)

// Player — страница плеера по адресу из API.
func (a *Alloha) Player(ctx context.Context, iframe, referer string) (AllohaPlayer, error) {
	hdr := map[string]string{"Accept": "text/html"}
	if referer != "" {
		hdr["Referer"] = referer
	}
	resp, err := a.c.Get(ctx, iframe, hdr)
	if err != nil {
		return AllohaPlayer{}, err
	}
	if resp.Status != 200 {
		return AllohaPlayer{}, statusErr("alloha: плеер", resp.Status)
	}
	p, err := ParseAllohaPlayer(resp.Text())
	if err != nil {
		return AllohaPlayer{}, err
	}
	p.URL = resp.URL.String()
	p.Origin = resp.URL.Scheme + "://" + resp.URL.Host
	return p, nil
}

// ParseAllohaPlayer разбирает страницу плеера.
func ParseAllohaPlayer(html string) (AllohaPlayer, error) {
	var p AllohaPlayer
	if m := allohaSignRe.FindStringSubmatch(html); m != nil {
		p.Sign = m[1]
	}
	if m := allohaUserRe.FindStringSubmatch(html); m != nil {
		p.Token = m[1]
	}
	m := allohaFileListRe.FindStringSubmatch(html)
	if m == nil || p.Sign == "" {
		// Плеер без списка — «контент не найден или недоступен в регионе».
		return AllohaPlayer{}, fmt.Errorf("alloha: на странице плеера нет файлов: %w", kernel.ErrNotFound)
	}
	// Список лежит JS-строкой в одинарных кавычках; кроме \' её экранирование
	// совпадает с JSON.
	var fl struct {
		Type   string          `json:"type"`
		Active json.RawMessage `json:"active"`
		All    json.RawMessage `json:"all"`
	}
	if err := json.Unmarshal([]byte(strings.ReplaceAll(m[1], `\'`, `'`)), &fl); err != nil {
		return AllohaPlayer{}, fmt.Errorf("alloha: список файлов не разобран: %w", kernel.ErrUnavailable)
	}
	p.Kind = fl.Type
	if f, ok := allohaFile(fl.Active); ok {
		p.Active = f
	}
	var walk func(json.RawMessage)
	walk = func(raw json.RawMessage) {
		if f, ok := allohaFile(raw); ok {
			p.Files = append(p.Files, f)
			return
		}
		obj := jsonEntries(raw)
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walk(obj[k])
		}
	}
	walk(fl.All)
	if len(p.Files) == 0 && p.Active.ID != "" {
		p.Files = []AllohaFile{p.Active}
	}
	if len(p.Files) == 0 {
		return AllohaPlayer{}, fmt.Errorf("alloha: список файлов пуст: %w", kernel.ErrNotFound)
	}
	return p, nil
}

// jsonEntries — элементы объекта или массива по ключу. PHP отдаёт массивом
// то, что пронумеровано подряд с нуля: сезон со спецвыпуском под номером 0
// приходит [{…},{…}], а не {"0":…,"1":…}, и без этого пропадал целиком.
func jsonEntries(raw json.RawMessage) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) == nil {
		return obj
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) != nil {
		return nil
	}
	out := make(map[string]json.RawMessage, len(arr))
	for i, v := range arr {
		out[strconv.Itoa(i)] = v
	}
	return out
}

// allohaFile: файл — объект с номером и озвучкой; всё остальное в списке —
// группировка (сезон, серия, озвучка, качество, «режиссёрская версия»).
func allohaFile(raw json.RawMessage) (AllohaFile, bool) {
	var f struct {
		ID            json.RawMessage `json:"id"`
		IDFile        json.RawMessage `json:"id_file"`
		Seasons       json.RawMessage `json:"seasons"`
		Episode       json.RawMessage `json:"episode"`
		Translation   string          `json:"translation"`
		IDTranslation json.RawMessage `json:"id_translation"`
		Quality       string          `json:"quality"`
		DirectorsCut  bool            `json:"directors_cut"`
		TypeList      string          `json:"typeList"`
	}
	if json.Unmarshal(raw, &f) != nil {
		return AllohaFile{}, false
	}
	id, tr := jsonScalar(f.ID), jsonScalar(f.IDTranslation)
	if id == "" || tr == "" {
		return AllohaFile{}, false
	}
	out := AllohaFile{
		ID: id, BaseID: jsonScalar(f.IDFile), TranslationID: tr,
		Translation: strings.TrimSpace(f.Translation), Quality: f.Quality,
		DirectorsCut: f.DirectorsCut || f.TypeList == "directors",
	}
	out.Season, _ = strconv.Atoi(jsonScalar(f.Seasons))
	out.Episode, _ = strconv.Atoi(jsonScalar(f.Episode))
	return out, true
}

// AllohaMedia — ответ /bnsi: что играет у файла.
type AllohaMedia struct {
	// Audios — дорожки звука, каждая своим потоком.
	Audios    []AllohaAudio
	Subtitles []AllohaText
	// EmbeddedAds — балансер вклеил рекламу прямо в поток.
	EmbeddedAds bool
	// Until — до какого момента балансер обещает ссылки (поле time).
	Until time.Time
	// Skips — что плеер балансера предлагает пропустить (поле skipTime,
	// «0-11,2921-3096»: заставка балансера и титры).
	Skips []Span
}

// AllohaAudio — дорожка звука: мастер-плейлист на каждое качество.
type AllohaAudio struct {
	Label     string
	Qualities map[int]string
}

// AllohaText — субтитры отдельным файлом.
type AllohaText struct {
	Label    string
	Language string
	URL      string
}

// Media — ссылки на файл. Подпись страницы одноразовая: второй вызов с той
// же страницей получит 404.
func (a *Alloha) Media(ctx context.Context, p AllohaPlayer, fileID string) (AllohaMedia, error) {
	kind := "movies"
	if p.Kind == "trailer" {
		kind = "trailers"
	}
	token := p.Token
	if token == "" {
		token = a.Token()
	}
	form := url.Values{"token": {token}, "av1": {"false"}, "autoplay": {"0"}, "audio": {""}, "subtitle": {""}}
	resp, err := a.c.PostForm(ctx, p.Origin+"/bnsi/"+kind+"/"+url.PathEscape(fileID), form, map[string]string{
		"Accept":           "*/*",
		"Origin":           p.Origin,
		"Referer":          p.URL,
		"X-Requested-With": "XMLHttpRequest",
		"Borth":            allohaFingerprint() + "|" + AllohaUnscramble(p.Sign),
	})
	if err != nil {
		return AllohaMedia{}, err
	}
	if resp.Status != 200 {
		// 404 здесь — и «нет такого файла», и «подпись не принята»: с
		// повтором по той же странице не лечится.
		return AllohaMedia{}, statusErr("alloha: ссылки", resp.Status)
	}
	return ParseAllohaMedia(resp.Body)
}

// ParseAllohaMedia разбирает ответ /bnsi.
func ParseAllohaMedia(body []byte) (AllohaMedia, error) {
	var raw struct {
		Error     string `json:"error"`
		HLSSource []struct {
			Label   string            `json:"label"`
			Quality map[string]string `json:"quality"`
		} `json:"hlsSource"`
		Tracks []struct {
			Kind     string `json:"kind"`
			Label    string `json:"label"`
			Src      string `json:"src"`
			Language string `json:"language"`
		} `json:"tracks"`
		HasEmbeddedAds bool   `json:"hasEmbeddedAds"`
		Time           int64  `json:"time"`
		SkipTime       string `json:"skipTime"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return AllohaMedia{}, fmt.Errorf("alloha: ответ ссылок не разобран: %w", kernel.ErrUnavailable)
	}
	var out AllohaMedia
	for _, h := range raw.HLSSource {
		a := AllohaAudio{Label: strings.TrimSpace(h.Label), Qualities: map[int]string{}}
		for q, u := range h.Quality {
			n, err := strconv.Atoi(strings.TrimSuffix(strings.ToLower(q), "p"))
			if err != nil || n <= 0 || u == "" {
				continue
			}
			a.Qualities[n] = u
		}
		if len(a.Qualities) > 0 {
			out.Audios = append(out.Audios, a)
		}
	}
	for _, t := range raw.Tracks {
		if t.Src != "" {
			out.Subtitles = append(out.Subtitles, AllohaText{Label: t.Label, Language: t.Language, URL: t.Src})
		}
	}
	if len(out.Audios) == 0 {
		msg := raw.Error
		if msg == "" {
			msg = "нет потоков"
		}
		return AllohaMedia{}, fmt.Errorf("alloha: %s: %w", msg, kernel.ErrNotFound)
	}
	out.EmbeddedAds = raw.HasEmbeddedAds
	out.Skips = ParseSpans(raw.SkipTime)
	if raw.Time > 0 {
		out.Until = time.UnixMilli(raw.Time)
	}
	return out, nil
}

// Stream — поток выбранной дорожки в лучшем качестве, какое сыграет
// клиент. Выше 1080p у балансера AV1 (сверено: 1440p и 2160p — av01 даже
// при av1=false), его берём, только если клиент прямо его заявил.
func (m AllohaMedia) Stream(audio, maxHeight int, av1 bool, playerOrigin string, now time.Time) (Stream, error) {
	if audio < 0 || audio >= len(m.Audios) {
		return Stream{}, fmt.Errorf("alloha: дорожки %d нет: %w", audio, kernel.ErrNotFound)
	}
	qs := m.Audios[audio].Qualities
	heights := make([]int, 0, len(qs))
	for h := range qs {
		if h > 1080 && !av1 {
			continue
		}
		heights = append(heights, h)
	}
	if len(heights) == 0 {
		return Stream{}, fmt.Errorf("alloha: подходящего качества нет: %w", kernel.ErrNotFound)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(heights)))
	best := heights[len(heights)-1]
	for _, h := range heights {
		if maxHeight <= 0 || h <= maxHeight {
			best = h
			break
		}
	}
	u := qs[best]
	// Ссылка живёт часы, но насколько — балансер не говорит прямо (time —
	// скорее срок сессии). Тикет обновляется сам за пять минут до срока,
	// поэтому короткий срок безопаснее угаданного длинного.
	exp := now.Add(3 * time.Hour)
	if !m.Until.IsZero() && m.Until.After(now.Add(30*time.Minute)) && m.Until.Before(exp) {
		exp = m.Until
	}
	return Stream{
		Protocol: "HLS",
		URL:      u,
		// Без Origin плеера CDN отвечает 403; Referer — как у браузера.
		Headers:        map[string]string{"Origin": playerOrigin, "Referer": playerOrigin + "/"},
		AllowedOrigins: []string{OriginOf(u)},
		ExpiresAt:      exp,
		Heights:        heights,
		Skips:          m.Skips,
	}, nil
}

// AllohaUnscramble — подпись для заголовка Borth из meta viewporti. Плеер
// переставляет символы тремя проходами (в его коде zy, zZ, z9); секрета в
// них нет, только порядок.
func AllohaUnscramble(s string) string {
	return allohaStride(allohaLowBit(allohaHighBit([]rune(s))))
}

// allohaHighBit раскладывает символы по группам длины двоичной записи
// позиции (старшие группы — первыми в строке) и собирает по позициям.
func allohaHighBit(s []rune) []rune {
	n := len(s)
	if n <= 1 {
		return s
	}
	bits := allohaBits(n)
	group := func(i int) int {
		c := 0
		for ; i > 0; i >>= 1 {
			c++
		}
		return c
	}
	return allohaRegroup(s, bits, group, true)
}

// allohaLowBit — то же по числу младших нулевых битов позиции (у нуля —
// самая старшая группа), группы по возрастанию.
func allohaLowBit(s []rune) []rune {
	n := len(s)
	if n <= 1 {
		return s
	}
	bits := allohaBits(n)
	group := func(i int) int {
		if i == 0 {
			return bits
		}
		c := 0
		for ; i&1 == 0; i >>= 1 {
			c++
		}
		return c
	}
	return allohaRegroup(s, bits, group, false)
}

func allohaBits(n int) int {
	b := 0
	for 1<<b < n {
		b++
	}
	return b
}

// allohaRegroup: строка — группы подряд (по возрастанию номера группы или,
// с desc, по убыванию); результат — символ i берётся из группы позиции i
// по очереди.
func allohaRegroup(s []rune, bits int, group func(int) int, desc bool) []rune {
	n := len(s)
	count := make([]int, bits+1)
	for i := 0; i < n; i++ {
		count[group(i)]++
	}
	parts := make([][]rune, bits+1)
	off := 0
	for k := 0; k <= bits; k++ {
		g := k
		if desc {
			g = bits - k
		}
		parts[g] = s[off : off+count[g]]
		off += count[g]
	}
	next := make([]int, bits+1)
	out := make([]rune, n)
	for i := 0; i < n; i++ {
		g := group(i)
		out[i] = parts[g][next[g]]
		next[g]++
	}
	return out
}

// allohaStride расставляет символы по позициям с шагом 2 по модулю
// ближайшего простого больше длины.
func allohaStride(s []rune) string {
	n := len(s)
	if n <= 1 {
		return string(s)
	}
	k := n + 1
	if k < 2 {
		k = 2
	}
	for !isPrime(k) {
		k++
	}
	used := make([]bool, n)
	order := make([]int, 0, n)
	for p := 0; len(order) < n; {
		p = (p + 2) % k
		if p < n && !used[p] {
			order = append(order, p)
			used[p] = true
		}
	}
	out := make([]rune, n)
	for i, pos := range order {
		out[pos] = s[i]
	}
	return string(out)
}

func isPrime(n int) bool {
	if n < 2 {
		return false
	}
	if n%2 == 0 {
		return n == 2
	}
	for d := 3; d*d <= n; d += 2 {
		if n%d == 0 {
			return false
		}
	}
	return true
}

// allohaFingerprint — отпечаток «браузера» для Borth. Плеер считает sha256
// от свойств браузера; сервер сверить его не может, но пустым не ждёт.
// Постоянный: один и тот же браузер от запроса к запросу.
func allohaFingerprint() string {
	sum := sha256.Sum256([]byte(UserAgent))
	return hex.EncodeToString(sum[:])
}
