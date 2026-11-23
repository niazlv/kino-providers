package kinopub

import (
	"context"
	"fmt"
	"strings"

	kp "github.com/niazlv/kinopub-downloader/pkg/kinopub"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

// Resolve выдаёт описание переноса для конкретной серии.
//
// Здесь встречаются специфика площадки и доставка — и дальше наружу уходит
// уже generic-описание, ничего не знающее о kino.pub (ADR-0002).
func (p *Provider) Resolve(ctx context.Context, req dp.ResolveRequest) (dp.Source, error) {
	// Озвучки у kinopub — дорожки внутри одного HLS, их выбирает плеер;
	// вариантов потока нет, и Variant здесь не нужен.
	ref, season, episode, cp := req.Ref, req.Season, req.Episode, req.Client
	it, err := p.item(ctx, ref.ItemID)
	if err != nil {
		return dp.Source{}, fmt.Errorf("kinopub: резолв %s: %w", ref, err)
	}
	v, err := pickVideo(it, season, episode)
	if err != nil {
		return dp.Source{}, fmt.Errorf("kinopub: %s s%02de%02d: %w", ref, season, episode, err)
	}
	f, err := pickFile(v.Files, cp)
	if err != nil {
		return dp.Source{}, fmt.Errorf("kinopub: %s s%02de%02d: %w", ref, season, episode, err)
	}

	// hls4 — мастер со всеми качествами, дорожками и субтитрами; именно он
	// нужен плееру. http (progressive mp4) — запасной путь для клиентов
	// без HLS.
	url, protocol := f.URL.HLS4, "HLS"
	if url == "" {
		url, protocol = f.URL.HLS, "HLS"
	}
	if url == "" || !cp.SupportsHLS {
		if f.URL.HTTP == "" {
			return dp.Source{}, fmt.Errorf("kinopub: %s: %w", ref, kernel.ErrUnavailable)
		}
		url, protocol = f.URL.HTTP, "PROGRESSIVE"
	}

	return dp.Source{
		Protocol: protocol,
		URL:      url,
		// Пусто по результату фазы 0: подписанные ссылки открываются без
		// единого заголовка, поэтому gateway не касается секретов.
		Headers:        nil,
		AllowedOrigins: allowedOrigins,
		// Подпись у CDN площадки — второй сегмент пути (/hls/<подпись>/…),
		// и она меняется в каждом тикете. Устойчив хвост после неё.
		CacheKeyPattern: segmentCacheKey,
		ExpiresAt:       f.Expires(),
		// Ссылка не привязана к IP в наблюдаемом поведении, но резолв и
		// отдача у нас и так идут через один egress, так что вопрос спорный
		// только теоретически.
		IPBound: false,
		// Источник укладывается в generic-перенос: обычный HLS с подписью
		// в URL, без попозиционного подписывания и без DRM.
		Passthrough: true,

		Audios:     toAudios(v.Audios),
		Subtitles:  toSubtitles(v.Subtitles),
		Renditions: toRenditions(v.Files),
	}, nil
}

// Voices — озвучки серии. У kinopub это дорожки одного потока, и выбирает
// их плеер; ответ площадки тот же, что у резолва, и из того же кеша, так
// что лишнего запроса к общему аккаунту нет.
func (p *Provider) Voices(ctx context.Context, ref kernel.ProviderRef, season, episode int) ([]dp.Voice, error) {
	it, err := p.item(ctx, ref.ItemID)
	if err != nil {
		return nil, fmt.Errorf("kinopub: озвучки %s: %w", ref, err)
	}
	v, err := pickVideo(it, season, episode)
	if err != nil {
		return nil, fmt.Errorf("kinopub: озвучки %s s%02de%02d: %w", ref, season, episode, err)
	}
	var out []dp.Voice
	seen := map[string]bool{}
	for _, a := range v.Audios {
		t := voiceTitle(a)
		k := dp.VoiceKey(t)
		if k == "" || seen[k] {
			continue // две дорожки одной студии (стерео и 5.1) — одна озвучка
		}
		seen[k] = true
		out = append(out, dp.Voice{Title: t})
	}
	return out, nil
}

// voiceTitle — дорожка в общем списке озвучек: студия, иначе вид
// («Оригинал»), иначе язык. Технические подписи («AAC 2.0»), которыми Label
// различает безымянные дорожки в утилите, человеку в плеере не нужны, а
// плейлист ту же дорожку зовёт «Track 1 (RUS)» — сойдутся они по языку.
func voiceTitle(a kp.AudioTrack) string {
	if a.Author != nil && a.Author.Name() != "" {
		return dp.VoiceTitle(a.Author.Name())
	}
	if n := a.Type.Name(); n != "" {
		return dp.VoiceTitle(n)
	}
	if l := dp.LanguageVoice(a.Lang); l != "" {
		return l
	}
	return a.Label()
}

// segmentCacheKey выделяет часть адреса сегмента, не зависящую от тикета.
//
// Проверено на живых адресах: хост и хвост стабильны, а второй сегмент пути
// после /hls/ — подпись со сроком, своя в каждом тикете.
const segmentCacheKey = `^https?://[^/]+/hls/[^/]+/(.+)$`

// pickVideo находит нужную серию. Для фильма сезон и номер игнорируются:
// у него один Video, и требовать от вызывающего знать это — лишнее.
func pickVideo(it kp.Item, season, episode int) (kp.Video, error) {
	if len(it.Seasons) == 0 {
		if len(it.Videos) == 0 {
			return kp.Video{}, kernel.ErrNotFound
		}
		return it.Videos[0], nil
	}
	for _, s := range it.Seasons {
		for _, v := range s.Episodes {
			if seasonOf(s.Number, v) == season && v.Number == episode {
				return v, nil
			}
		}
	}
	return kp.Video{}, kernel.ErrNotFound
}

// pickFile выбирает рендишен под клиента.
//
// Площадка отдаёт каждое качество в двух кодеках, h264 и h265, — поэтому
// несовместимость с HEVC решается ВЫБОРОМ, а не перекодированием (ADR-0003).
// Правило: сначала отсекаем неподдерживаемые кодеки и слишком высокие
// разрешения, затем берём максимальное из оставшегося.
func pickFile(files []kp.File, cp dp.ClientProfile) (kp.File, error) {
	if len(files) == 0 {
		return kp.File{}, kernel.ErrNotFound
	}
	var best kp.File
	var found bool
	for _, f := range files {
		if !codecAllowed(f.Codec, cp.Codecs) {
			continue
		}
		if cp.MaxHeight > 0 && f.H > cp.MaxHeight {
			continue
		}
		if !found || f.H > best.H {
			best, found = f, true
		}
	}
	if found {
		return best, nil
	}
	// Ничего не подошло: отдаём самый скромный h264 вместо отказа —
	// показать в низком качестве лучше, чем не показать.
	for _, f := range files {
		if isH264(f.Codec) && (!found || f.H < best.H) {
			best, found = f, true
		}
	}
	if !found {
		return kp.File{}, kernel.ErrNotFound
	}
	return best, nil
}

func isH264(codec string) bool {
	c := strings.ToLower(codec)
	return strings.Contains(c, "264") || strings.Contains(c, "avc")
}

// codecAllowed сверяет кодек файла со списком поддерживаемых клиентом.
// Пустой список означает «клиент не сказал» — тогда пропускаем всё и
// полагаемся на плеер.
func codecAllowed(fileCodec string, supported []string) bool {
	if len(supported) == 0 {
		return true
	}
	c := strings.ToLower(fileCodec)
	for _, s := range supported {
		s = strings.ToLower(s)
		switch {
		case (strings.Contains(c, "264") || strings.Contains(c, "avc")) &&
			(strings.Contains(s, "avc") || strings.Contains(s, "264")):
			return true
		case (strings.Contains(c, "265") || strings.Contains(c, "hev")) &&
			(strings.Contains(s, "hvc") || strings.Contains(s, "hev") || strings.Contains(s, "265")):
			return true
		}
	}
	return false
}

func toAudios(in []kp.AudioTrack) []dp.AudioTrack {
	out := make([]dp.AudioTrack, 0, len(in))
	for _, a := range in {
		out = append(out, dp.AudioTrack{
			ID:       fmt.Sprint(a.ID),
			Language: a.Lang,
			// Подпись — это студия озвучки, а не язык: у русского релиза
			// десяток дорожек на одном языке, и различить их иначе нельзя.
			Title: a.Label(),
			Codec: a.Codec,
		})
	}
	return out
}

func toSubtitles(in []kp.Subtitle) []dp.TextTrack {
	out := make([]dp.TextTrack, 0, len(in))
	for i, s := range in {
		out = append(out, dp.TextTrack{
			ID:       fmt.Sprint(i),
			Language: s.Lang,
			Title:    s.Lang,
			URL:      s.URL,
			Format:   strings.TrimPrefix(strings.ToLower(pathExt(s.File)), "."),
		})
	}
	return out
}

func toRenditions(files []kp.File) []dp.Rendition {
	out := make([]dp.Rendition, 0, len(files))
	for _, f := range files {
		out = append(out, dp.Rendition{Height: f.H, Codec: f.Codec})
	}
	return out
}

func pathExt(p string) string {
	if i := strings.LastIndex(p, "."); i >= 0 {
		return p[i:]
	}
	return ""
}
