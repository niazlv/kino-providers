package jutsu

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

// Ранги вариантов: меньше — охотнее по умолчанию. Alloha отдаёт 1080p (выше
// — AV1) и внешние субтитры, CVH — 1080p и суточную ссылку, Kodik — 720p.
const (
	rankAlloha      = 0
	rankCVH         = 1
	rankKodik       = 3
	rankAllohaOther = 5 // оригинал, украинская, «Субтитры»
)

// Episodes — серии тайтла в нумерации площадки: у сериала сезон 1 (страница
// и есть один сезон), у фильма — единственная «серия» 0/1, как у kinopub.
//
// Список — со страницы, если площадка его перечисляет (j10), иначе у CVH
// (он же отдаёт озвучки), без него — у Kodik; без обоих остаётся счётчик
// вышедших серий. Длительность — одна на страницу: у серий она лишь оценка.
func (p *Provider) Episodes(ctx context.Context, ref kernel.ProviderRef) ([]dp.Episode, error) {
	pg, err := p.eng.page(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	dur := pg.Minutes * 60
	if pg.Movie {
		if d := pg.EpisodeSecs[1]; d > 0 {
			return []dp.Episode{{Ref: ref, SeasonNo: 0, EpisodeNo: 1, DurationSec: d}}, nil
		}
		return []dp.Episode{{Ref: ref, SeasonNo: 0, EpisodeNo: 1, DurationSec: dur, DurationApprox: dur > 0}}, nil
	}
	nums := map[int]bool{}
	for _, n := range pg.EpisodeNums {
		nums[n] = true
	}
	if len(nums) == 0 {
		if pls, err := p.eng.players(ctx, pg, 1); err == nil {
			if pl, err := p.playlist(ctx, pls); err == nil {
				for _, it := range pl.Items {
					if it.Episode > 0 {
						nums[it.Episode] = true
					}
				}
			}
			if len(nums) == 0 {
				if kp, err := p.kodikPage(ctx, pls); err == nil {
					for _, e := range mainSeason(kp.Episodes) {
						nums[e.Number] = true
					}
					if len(nums) == 0 && kp.VType == "video" {
						// ONA или спешл одним видео: сериал из одной серии.
						nums[1] = true
					}
				}
			}
		}
	}
	if len(nums) == 0 {
		for n := 1; n <= pg.Aired; n++ {
			nums[n] = true
		}
	}
	out := make([]dp.Episode, 0, len(nums))
	for n := range nums {
		e := dp.Episode{Ref: ref, SeasonNo: 1, EpisodeNo: n, DurationSec: dur, DurationApprox: dur > 0}
		if d := pg.EpisodeSecs[n]; d > 0 {
			e.DurationSec, e.DurationApprox = d, false
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EpisodeNo < out[j].EpisodeNo })
	return out, nil
}

// mainSeason — серии основного сезона у Kodik: спешлы (сезон 0) в
// нумерацию сериала не входят.
func mainSeason(eps []embeds.KodikEpisode) []embeds.KodikEpisode {
	counts := map[int]int{}
	for _, e := range eps {
		if e.Season > 0 {
			counts[e.Season]++
		}
	}
	best, n := 0, -1
	for s, c := range counts {
		if c > n || c == n && s < best {
			best, n = s, c
		}
	}
	var out []embeds.KodikEpisode
	for _, e := range eps {
		if e.Season == best {
			out = append(out, e)
		}
	}
	return out
}

func (p *Provider) playlist(ctx context.Context, pls players) (embeds.CVHPlaylist, error) {
	if pls.MAL == "" || pls.CVHPub == "" {
		return embeds.CVHPlaylist{}, fmt.Errorf("%s: нет CVH: %w", p.name, kernel.ErrNotFound)
	}
	key := pls.CVHPub + "/" + pls.MAL
	if pl, ok := p.playlists.Get(key); ok {
		return pl, nil
	}
	pl, err := p.cvh.Playlist(ctx, pls.CVHPub, "mali", pls.MAL)
	if err != nil {
		return embeds.CVHPlaylist{}, err
	}
	p.playlists.Put(key, pl)
	return pl, nil
}

func (p *Provider) kodikPage(ctx context.Context, pls players) (embeds.KodikPage, error) {
	if pls.Kodik == "" {
		return embeds.KodikPage{}, fmt.Errorf("%s: нет Kodik: %w", p.name, kernel.ErrNotFound)
	}
	return p.kodikCached(ctx, pls.Kodik, func() (embeds.KodikPage, error) {
		return p.kodik.Page(ctx, pls.Kodik, pls.Referer)
	})
}

func (p *Provider) kodikCached(ctx context.Context, key string, load func() (embeds.KodikPage, error)) (embeds.KodikPage, error) {
	if kp, ok := p.kodikPg.Get(key); ok {
		return kp, nil
	}
	// Отказ тоже запоминается: тайтл, запрещённый у Kodik (такие есть и для
	// российского адреса), иначе спрашивался бы на каждом тикете.
	if err, ok := p.kodikErr.Get(key); ok {
		return embeds.KodikPage{}, err
	}
	kp, err := load()
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			p.kodikErr.Put(key, err)
		}
		return embeds.KodikPage{}, err
	}
	p.kodikPg.Put(key, kp)
	return kp, nil
}

// session — всё, что резолв одной серии узнал о её плеерах. Страница Alloha
// одноразовая (подпись сгорает на первом запросе ссылок), поэтому помнится,
// тронута ли она.
type session struct {
	pg      titlePage
	pls     players
	episode int

	cvh embeds.CVHPlaylist
	kp  embeds.KodikPage

	al      embeds.AllohaPlayer
	alUsed  bool
	alFiles map[string]embeds.AllohaFile
}

// Resolve выдаёт поток серии в выбранной озвучке.
//
// Озвучка у этих площадок — не дорожка в HLS, а отдельный плеер и поток,
// поэтому варианты перечисляются здесь, и выбор делается резолвом. Без
// явного выбора пробуются по порядку: серии может не оказаться у первого
// плеера, и это не повод отказывать.
func (p *Provider) Resolve(ctx context.Context, req dp.ResolveRequest) (dp.Source, error) {
	s, err := p.session(ctx, req.Ref.ItemID, req.Episode)
	if err != nil {
		return dp.Source{}, err
	}
	opts, err := p.options(ctx, s)
	if err != nil {
		return dp.Source{}, err
	}
	order := embeds.Order(opts, req.Variant, req.VariantLabel)
	if len(order) == 0 {
		return dp.Source{}, fmt.Errorf("%s: %s e%d: вариант %q: %w", p.name, s.pg.ID, req.Episode, req.Variant, kernel.ErrNotFound)
	}

	var lastErr error
	for i, o := range order {
		if i >= 4 {
			break
		}
		src, err := p.stream(ctx, s, o, req)
		if err != nil {
			lastErr = err
			if req.Variant != "" || errors.Is(err, context.Canceled) {
				break
			}
			continue
		}
		src.Variants = make([]dp.Variant, 0, len(opts))
		for _, x := range opts {
			src.Variants = append(src.Variants, dp.Variant{ID: x.ID, Title: x.Title, Player: x.Player})
		}
		src.Variant = o.ID
		return src, nil
	}
	return dp.Source{}, fmt.Errorf("%s: %s e%d: %w", p.name, s.pg.ID, req.Episode, lastErr)
}

// session — страница тайтла и плееры серии: с этого начинаются резолв,
// список озвучек и разметка.
func (p *Provider) session(ctx context.Context, itemID string, episode int) (*session, error) {
	pg, err := p.eng.page(ctx, itemID)
	if err != nil {
		return nil, err
	}
	pls, err := p.eng.players(ctx, pg, episode)
	if err != nil {
		return nil, err
	}
	if pls.empty() {
		return nil, fmt.Errorf("%s: у %s нет плееров: %w", p.name, pg.ID, kernel.ErrNotFound)
	}
	return &session{pg: pg, pls: pls, episode: episode}, nil
}

// Voices — озвучки серии без выдачи потока (CapVoices): те же списки
// плееров, что резолв спрашивает первым и держит в кеше.
func (p *Provider) Voices(ctx context.Context, ref kernel.ProviderRef, _, episode int) ([]dp.Voice, error) {
	s, err := p.session(ctx, ref.ItemID, episode)
	if err != nil {
		return nil, err
	}
	opts, err := p.options(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]dp.Voice, 0, len(opts))
	for _, o := range opts {
		out = append(out, dp.Voice{Title: o.Title, Variant: o.ID, Player: o.Player})
	}
	return out, nil
}

// Segments — разметка пропуска серии (CapSegments). Отдельным запросом она
// нужна только Kodik: у него разметка лежит на странице самой серии, и
// резолв её не ждёт. Alloha отдаёт её вместе со ссылками (Source.Segments),
// у CVH её нет вовсе.
func (p *Provider) Segments(ctx context.Context, req dp.ResolveRequest) ([]dp.Segment, error) {
	trID, ok := strings.CutPrefix(req.Variant, "kodik:")
	if !ok {
		return nil, fmt.Errorf("%s: у варианта %q разметки нет: %w", p.name, req.Variant, kernel.ErrNotFound)
	}
	s, err := p.session(ctx, req.Ref.ItemID, req.Episode)
	if err != nil {
		return nil, err
	}
	if s.kp, err = p.kodikPage(ctx, s.pls); err != nil {
		return nil, err
	}
	tr, kp, direct, err := p.kodikTranslation(ctx, s, trID)
	if err != nil {
		return nil, err
	}
	if direct || s.pg.Movie || len(kp.Episodes) == 0 {
		return embeds.Segments(kp.Skips), nil
	}
	for _, e := range mainSeason(kp.Episodes) {
		if e.Number != req.Episode || e.Other {
			continue
		}
		if e.ID == kp.VID && e.Hash == kp.VHash {
			return embeds.Segments(kp.Skips), nil
		}
		sp, err := p.kodik.Seria(ctx, kodikOrigin(kp), e.ID, e.Hash, tr.ID, s.pls.Referer)
		if err != nil {
			return nil, err
		}
		return embeds.Segments(sp.Skips), nil
	}
	return nil, fmt.Errorf("kodik: %s e%d: %w", tr.Title, req.Episode, kernel.ErrNotFound)
}

// options — какие озвучки есть у серии. Плееры — разные хосты со своими
// паузами, поэтому спрашиваются параллельно.
func (p *Provider) options(ctx context.Context, s *session) ([]embeds.Option, error) {
	var (
		cvhErr, kpErr, alErr error
		wg                   sync.WaitGroup
	)
	if s.pls.MAL != "" && s.pls.CVHPub != "" {
		wg.Add(1)
		go func() { defer wg.Done(); s.cvh, cvhErr = p.playlist(ctx, s.pls) }()
	} else {
		cvhErr = kernel.ErrNotFound
	}
	if s.pls.Kodik != "" {
		wg.Add(1)
		go func() { defer wg.Done(); s.kp, kpErr = p.kodikPage(ctx, s.pls) }()
	} else {
		kpErr = kernel.ErrNotFound
	}
	if s.pls.Alloha != "" {
		wg.Add(1)
		go func() { defer wg.Done(); s.al, alErr = p.alloha.Player(ctx, s.pls.Alloha, s.pls.Referer) }()
	} else {
		alErr = kernel.ErrNotFound
	}
	wg.Wait()

	var opts []embeds.Option
	var errs []error
	keep := func(err error) {
		// «Нет такого плеера» — не ошибка. Kodik из-за границы отвечает
		// «запрещено в стране» — это ошибка маршрута, и её надо видеть, если
		// других вариантов нет.
		if !errors.Is(err, kernel.ErrNotFound) {
			errs = append(errs, err)
		}
	}

	if alErr == nil {
		season, episode, serial := allohaEpisode(s.pls.Alloha, s.al)
		s.alFiles = allohaFiles(s.al, serial, season, episode)
		opts = append(opts, allohaOptions(s.alFiles, s.al.Active)...)
	} else {
		keep(alErr)
	}

	if cvhErr == nil {
		seen := map[string]bool{}
		for _, it := range s.cvh.Items {
			if !s.pg.Movie && it.Episode != s.episode {
				continue
			}
			v := it.Voice()
			if seen[v] {
				continue
			}
			seen[v] = true
			opts = append(opts, embeds.Option{ID: "cvh:" + v, Title: v, Player: "CVH", Rank: rankCVH})
		}
	} else {
		keep(cvhErr)
	}

	if kpErr == nil {
		seen := map[string]bool{}
		for _, tr := range s.kp.Translations {
			// Одна озвучка бывает в списке дважды (сверено на jutsu.tv).
			if seen[tr.ID] || !s.pg.Movie && !covers(tr, s.episode, s.kp) {
				continue
			}
			seen[tr.ID] = true
			opts = append(opts, embeds.Option{ID: "kodik:" + tr.ID, Title: tr.Title, Player: "Kodik", Rank: rankKodik})
		}
	} else {
		keep(kpErr)
	}

	if len(opts) == 0 {
		if len(errs) > 0 {
			return nil, errors.Join(errs...)
		}
		return nil, fmt.Errorf("%s: у серии %d нет озвучек: %w", p.name, s.episode, kernel.ErrNotFound)
	}
	return opts, nil
}

var rangeRe = regexp.MustCompile(`^\s*(\d+)\s*(?:-\s*(\d+))?\s*$`)

// covers — есть ли у озвучки Kodik эта серия. Точный ответ дал бы только
// iframe озвучки; атрибут «1069-1178» или «11» даёт его без запроса.
func covers(tr embeds.KodikTranslation, episode int, kp embeds.KodikPage) bool {
	if kp.VType == "video" {
		// Одиночное видео (ONA, спешл): у его озвучек счётчик серий «0», а
		// играют они ту единственную серию.
		return episode <= 1
	}
	if tr.Selected {
		if kp.VType == "seria" {
			return true // iframe одной серии: выбранная озвучка её и играет
		}
		for _, e := range mainSeason(kp.Episodes) {
			if e.Number == episode && !e.Other {
				return true
			}
		}
	}
	m := rangeRe.FindStringSubmatch(tr.EpisodeCount)
	if m == nil {
		return true // не сказано — пусть решит резолв
	}
	a, _ := strconv.Atoi(m[1])
	if m[2] == "" {
		return episode >= 1 && episode <= a
	}
	b, _ := strconv.Atoi(m[2])
	return episode >= a && episode <= b
}

func (p *Provider) stream(ctx context.Context, s *session, o embeds.Option, req dp.ResolveRequest) (dp.Source, error) {
	switch {
	case strings.HasPrefix(o.ID, "cvh:"):
		voice := strings.TrimPrefix(o.ID, "cvh:")
		for _, it := range s.cvh.Items {
			if it.Voice() == voice && (s.pg.Movie || it.Episode == req.Episode) {
				v, err := p.cvh.Video(ctx, it.VKID)
				if err != nil {
					return dp.Source{}, err
				}
				src := toSource(v.Stream)
				// CVH подписывает ссылку под адрес резолва; шлюз и так идёт
				// тем же маршрутом, но флаг честно говорит, что иначе нельзя.
				src.IPBound = true
				return src, nil
			}
		}
		return dp.Source{}, fmt.Errorf("cvh: %s e%d: %w", voice, req.Episode, kernel.ErrNotFound)

	case strings.HasPrefix(o.ID, "kodik:"):
		st, err := p.kodikStream(ctx, s, strings.TrimPrefix(o.ID, "kodik:"), req)
		if err != nil {
			return dp.Source{}, err
		}
		return toSource(st), nil

	case strings.HasPrefix(o.ID, "alloha:"):
		f, ok := s.alFiles[o.ID]
		if !ok {
			return dp.Source{}, fmt.Errorf("alloha: варианта %s нет: %w", o.ID, kernel.ErrNotFound)
		}
		if s.alUsed {
			// Подпись страницы одноразовая: следующая попытка — со свежей.
			pl, err := p.alloha.Player(ctx, s.pls.Alloha, s.pls.Referer)
			if err != nil {
				return dp.Source{}, err
			}
			s.al = pl
		}
		s.alUsed = true
		return p.allohaStream(ctx, s.al, f, req)
	}
	return dp.Source{}, fmt.Errorf("%s: вариант %q: %w", p.name, o.ID, kernel.ErrInvalidInput)
}

// kodikOrigin — хост плеера Kodik, с которого открыта страница.
func kodikOrigin(kp embeds.KodikPage) string {
	if u, err := url.Parse(kp.URL); err == nil && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return "https://kodikplayer.com"
}

// kodikTranslation — страница одной озвучки Kodik. direct — iframe площадки
// уже стоит на этой серии (или фильме) в этой озвучке, и его страница и
// есть нужная.
func (p *Provider) kodikTranslation(ctx context.Context, s *session, trID string) (embeds.KodikTranslation, embeds.KodikPage, bool, error) {
	var tr *embeds.KodikTranslation
	for i := range s.kp.Translations {
		if s.kp.Translations[i].ID == trID {
			tr = &s.kp.Translations[i]
		}
	}
	if tr == nil {
		return embeds.KodikTranslation{}, embeds.KodikPage{}, false, fmt.Errorf("kodik: озвучки %s нет: %w", trID, kernel.ErrNotFound)
	}
	if tr.Selected && (s.kp.VType == "seria" || s.pg.Movie) {
		return *tr, s.kp, true, nil
	}
	// Страница одной озвучки: у «смешанной» недостающие серии добиты чужой
	// озвучкой, и выбранная студия молча подменилась бы.
	kp, err := p.kodikCached(ctx, "tr:"+tr.MediaType+"/"+tr.MediaID+"/"+tr.ID, func() (embeds.KodikPage, error) {
		return p.kodik.TranslationPage(ctx, kodikOrigin(s.kp), *tr, s.pls.Referer)
	})
	return *tr, kp, false, err
}

func (p *Provider) kodikStream(ctx context.Context, s *session, trID string, req dp.ResolveRequest) (embeds.Stream, error) {
	tr, kp, direct, err := p.kodikTranslation(ctx, s, trID)
	if err != nil {
		return embeds.Stream{}, err
	}
	if direct || s.pg.Movie || len(kp.Episodes) == 0 {
		return p.kodik.Stream(ctx, kp, kp.VType, kp.VID, kp.VHash, req.Client.MaxHeight)
	}
	for _, e := range mainSeason(kp.Episodes) {
		if e.Number == req.Episode && !e.Other {
			return p.kodik.Stream(ctx, kp, "seria", e.ID, e.Hash, req.Client.MaxHeight)
		}
	}
	return embeds.Stream{}, fmt.Errorf("kodik: %s e%d: %w", tr.Title, req.Episode, kernel.ErrNotFound)
}

func toSource(st embeds.Stream) dp.Source {
	rends := make([]dp.Rendition, 0, len(st.Heights))
	for _, h := range st.Heights {
		rends = append(rends, dp.Rendition{Height: h})
	}
	return dp.Source{
		Protocol:       st.Protocol,
		URL:            st.URL,
		Headers:        st.Headers,
		AllowedOrigins: st.AllowedOrigins,
		ExpiresAt:      st.ExpiresAt,
		Passthrough:    true,
		// Рекламы внутри потоков у этих плееров нет (сверено), но вклейка
		// с чужого домена — известный приём: вырезаем, а не отдаём отказ.
		DropOutsideOrigins: true,
		Renditions:         rends,
		// Разметка пропуска, если плеер отдал её вместе со ссылками: Alloha —
		// всегда, Kodik — когда поток с той же страницы.
		Segments: embeds.Segments(st.Skips),
	}
}

// EpisodeThumbnail — кадр серии из описания видео у CVH: своих кадров у
// площадок нет, а у CVH он есть у каждого видео.
func (p *Provider) EpisodeThumbnail(ctx context.Context, ref kernel.ProviderRef, _, episode int) (string, error) {
	pg, err := p.eng.page(ctx, ref.ItemID)
	if err != nil {
		return "", err
	}
	pls, err := p.eng.players(ctx, pg, episode)
	if err != nil {
		return "", err
	}
	pl, err := p.playlist(ctx, pls)
	if err != nil {
		return "", err
	}
	return embeds.CVHThumbnail(ctx, p.cvh, pl, episode, pg.Movie)
}

// --- Alloha. Выбор файла и дорожки — тот же, что у площадки lordfilm
// (providers/lordfilm/resolve.go): правила балансера одни.

// allohaEpisode — какую серию в нумерации балансера показывает iframe:
// площадка кладёт её в параметры season и episode. Без них — фильм, а если
// параметров нет, но плеер сериальный, — серия активного файла.
func allohaEpisode(iframe string, pl embeds.AllohaPlayer) (season, episode int, serial bool) {
	if u, err := url.Parse(iframe); err == nil {
		q := u.Query()
		season, _ = strconv.Atoi(q.Get("season"))
		episode, _ = strconv.Atoi(q.Get("episode"))
	}
	if pl.Kind != "serial" {
		return 0, 0, false
	}
	if season == 0 || episode == 0 {
		season, episode = pl.Active.Season, pl.Active.Episode
	}
	return season, episode, true
}

// allohaFiles — файлы этой серии по озвучкам. Режиссёрская версия фильма —
// отдельное произведение по длительности, прогресс с ней не сошёлся бы.
func allohaFiles(pl embeds.AllohaPlayer, serial bool, season, episode int) map[string]embeds.AllohaFile {
	out := map[string]embeds.AllohaFile{}
	for _, f := range pl.Files {
		if serial && (f.Season != season || f.Episode != episode) || f.DirectorsCut {
			continue
		}
		id := "alloha:" + f.TranslationID
		if _, dup := out[id]; !dup {
			out[id] = f
		}
	}
	return out
}

func allohaOptions(files map[string]embeds.AllohaFile, active embeds.AllohaFile) []embeds.Option {
	opts := make([]embeds.Option, 0, len(files))
	for id, f := range files {
		rank := rankAlloha + 1
		switch {
		case f.TranslationID == active.TranslationID:
			rank = rankAlloha
		case foreign(f.Translation) || subtitlesOnly(f.Translation):
			rank = rankAllohaOther
		}
		opts = append(opts, embeds.Option{ID: id, Title: f.Translation, Player: "Alloha", Rank: rank})
	}
	// Порядок карты случаен, а Order сортирует устойчиво: без этого равные
	// по рангу озвучки шли бы в разном порядке от тикета к тикету.
	sort.Slice(opts, func(i, j int) bool {
		if opts[i].Rank != opts[j].Rank {
			return opts[i].Rank < opts[j].Rank
		}
		return opts[i].Title < opts[j].Title
	})
	return opts
}

// subtitlesOnly — вариант «Субтитры» («Укр. Субтитры»): оригинальная дорожка
// и подписи, а не озвучка.
func subtitlesOnly(name string) bool {
	return strings.Contains(strings.ToLower(name), "субтитр")
}

// foreign — озвучка не на русском: оригинал, украинская, казахская.
func foreign(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "оригинал") || strings.Contains(n, "укр") || strings.Contains(n, "казах")
}

func (p *Provider) allohaStream(ctx context.Context, pl embeds.AllohaPlayer, f embeds.AllohaFile, req dp.ResolveRequest) (dp.Source, error) {
	m, err := p.alloha.Media(ctx, pl, f.ID)
	if err != nil {
		return dp.Source{}, err
	}
	st, err := m.Stream(audioFor(f, m.Audios), req.Client.MaxHeight, av1(req.Client.Codecs), pl.Origin, time.Now())
	if err != nil {
		return dp.Source{}, err
	}
	src := toSource(st)
	src.Subtitles = allohaSubtitles(f, m.Subtitles)
	// Файлы субтитров шлюз тянет по тем же правилам, что и поток: их хост
	// обязан быть в списке тикета.
	for _, x := range src.Subtitles {
		if o := embeds.OriginOf(x.URL); o != "" && !slices.Contains(src.AllowedOrigins, o) {
			src.AllowedOrigins = append(src.AllowedOrigins, o)
		}
	}
	return src, nil
}

// allohaSubtitles — субтитры файла: отдельные VTT рядом с потоком, их отдаёт
// шлюз по тикету. В варианте «Субтитры» играет оригинальная дорожка, и
// подписи включаются сразу.
func allohaSubtitles(f embeds.AllohaFile, texts []embeds.AllohaText) []dp.TextTrack {
	out := make([]dp.TextTrack, 0, len(texts))
	for i, t := range texts {
		out = append(out, dp.TextTrack{
			ID: "s" + strconv.Itoa(i), Language: t.Language, Title: t.Label,
			URL: t.URL, Format: "vtt", Sidecar: true,
		})
	}
	if !subtitlesOnly(f.Translation) {
		return out
	}
	want := "rus"
	if strings.Contains(strings.ToLower(f.Translation), "укр") {
		want = "ukr"
	}
	for i, t := range texts {
		if textLang(t) == want {
			out[i].Default = true
			break
		}
	}
	return out
}

// textLang — язык субтитров трёхбуквенным кодом: из поля language, а без
// него — из подписи «(Russian) …».
func textLang(t embeds.AllohaText) string {
	switch l := strings.ToLower(t.Language); l {
	case "ru":
		return "rus"
	case "uk":
		return "ukr"
	case "":
	default:
		return l
	}
	l := strings.ToLower(t.Label)
	switch {
	case strings.HasPrefix(l, "(russian)"):
		return "rus"
	case strings.HasPrefix(l, "(ukrainian)"):
		return "ukr"
	}
	return ""
}

// audioFor — какая дорожка файла играет выбранную озвучку: своя у озвучки —
// первая; «Украинский», «Оригинальный», «Субтитры» — дорожки файла дубляжа
// (BaseID), нужная выбирается по языку в подписи.
func audioFor(f embeds.AllohaFile, audios []embeds.AllohaAudio) int {
	if f.BaseID == "" {
		return 0
	}
	n := strings.ToLower(f.Translation)
	original := subtitlesOnly(n) || strings.Contains(n, "оригинал")
	for i, a := range audios {
		l := strings.ToLower(a.Label)
		switch {
		case original:
			if !strings.HasPrefix(l, "(russian)") && !strings.HasPrefix(l, "(ukrainian)") {
				return i
			}
		case strings.Contains(n, "укр"):
			if strings.HasPrefix(l, "(ukrainian)") || strings.Contains(l, "укр") {
				return i
			}
		default:
			if strings.Contains(l, n) {
				return i
			}
		}
	}
	return 0
}

// av1 — заявил ли клиент AV1: выше 1080p балансер отдаёт только его.
func av1(codecs []string) bool {
	for _, c := range codecs {
		c = strings.ToLower(c)
		if strings.HasPrefix(c, "av01") || c == "av1" {
			return true
		}
	}
	return false
}
