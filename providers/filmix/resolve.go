package filmix

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	dp "github.com/niazleushkin/kino/internal/domain/provider"
	"github.com/niazleushkin/kino/providers/embeds"
)

func parseHits(body []byte) ([]hit, error) {
	var hits []hit
	if err := json.Unmarshal(body, &hits); err != nil {
		// Пустой поиск API отдаёт и как {} — это «ничего», а не сбой.
		if strings.HasPrefix(strings.TrimSpace(string(body)), "{") {
			return nil, nil
		}
		return nil, fmt.Errorf("filmix: поиск не разобран: %w", kernel.ErrUnavailable)
	}
	return hits, nil
}

func sortedKeys[V any](m map[int]V) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// files — сколько файлов в карточке: мерило, какой из двойников полнее.
func (p *post) files() int {
	n := len(p.movie)
	for _, s := range p.series {
		for _, fs := range s {
			n += len(fs)
		}
	}
	return n
}

// filesFor — файлы серии (у фильма — сам фильм) по озвучкам, в порядке
// площадки.
func (p *post) filesFor(season, episode int) []file {
	if !p.Serial() {
		return p.movie
	}
	return p.series[season][episode]
}

// playable — файлы, которые этот клиент сыграет, и лучшее качество каждого.
// Украинские озвучки — в конце: семья смотрит по-русски, а Filmix часто
// ставит украинскую второй.
func (p *Provider) playable(files []file, client dp.ClientProfile) ([]file, []int) {
	limit := p.maxHeight
	if client.MaxHeight > 0 && client.MaxHeight < limit {
		limit = client.MaxHeight
	}
	hevcOK := hevcSupported(client.Codecs)
	var ru, ua []file
	var ruQ, uaQ []int
	for _, f := range files {
		if f.hevc() && !hevcOK {
			continue
		}
		q := 0
		for _, h := range f.Qualities {
			if h <= limit && h > q {
				q = h
			}
		}
		if q == 0 {
			continue
		}
		if ukrainian(f.Voice) {
			ua, uaQ = append(ua, f), append(uaQ, q)
		} else {
			ru, ruQ = append(ru, f), append(ruQ, q)
		}
	}
	return append(ru, ua...), append(ruQ, uaQ...)
}

func hevcSupported(codecs []string) bool {
	for _, c := range codecs {
		c = strings.ToLower(c)
		if strings.Contains(c, "hev") || strings.Contains(c, "hvc") || strings.Contains(c, "265") {
			return true
		}
	}
	return false
}

// Resolve — файл серии в выбранной озвучке. Карточка читается заново:
// подпись в адресах файлов у каждой выдачи своя.
func (p *Provider) Resolve(ctx context.Context, req dp.ResolveRequest) (dp.Source, error) {
	pt, err := p.fetchPost(ctx, req.Ref.ItemID)
	if err != nil {
		return dp.Source{}, err
	}
	files, heights := p.playable(pt.filesFor(req.Season, req.Episode), req.Client)
	if len(files) == 0 {
		return dp.Source{}, fmt.Errorf("filmix: %s s%de%d нет: %w", req.Ref.ItemID, req.Season, req.Episode, kernel.ErrNotFound)
	}
	pick := 0
	switch {
	case req.Variant != "":
		for i, f := range files {
			if f.Voice == req.Variant {
				pick = i
				break
			}
		}
	case req.VariantLabel != "":
		want := dp.VoiceKey(req.VariantLabel)
		for i, f := range files {
			if dp.VoiceKey(voiceTitle(f.Voice)) == want {
				pick = i
				break
			}
		}
	}
	f, q := files[pick], heights[pick]
	u := f.url(q)
	variants := make([]dp.Variant, 0, len(files))
	for _, v := range files {
		variants = append(variants, dp.Variant{ID: v.Voice, Title: voiceTitle(v.Voice)})
	}
	return dp.Source{
		Protocol:       "PROGRESSIVE",
		URL:            u,
		Headers:        map[string]string{"User-Agent": appUA},
		AllowedOrigins: []string{embeds.OriginOf(u)},
		ExpiresAt:      time.Now().Add(linkTTL),
		Variants:       variants,
		Variant:        f.Voice,
		Renditions:     []dp.Rendition{{Height: q}},
	}, nil
}

// Voices — озвучки серии без выдачи потока (CapVoices).
func (p *Provider) Voices(ctx context.Context, ref kernel.ProviderRef, season, episode int) ([]dp.Voice, error) {
	pt, err := p.post(ctx, ref.ItemID)
	if err != nil {
		return nil, err
	}
	files, _ := p.playable(pt.filesFor(season, episode), dp.ClientProfile{})
	if len(files) == 0 {
		return nil, fmt.Errorf("filmix: %s s%de%d нет: %w", ref.ItemID, season, episode, kernel.ErrNotFound)
	}
	out := make([]dp.Voice, 0, len(files))
	for _, f := range files {
		out = append(out, dp.Voice{Title: voiceTitle(f.Voice), Variant: f.Voice})
	}
	return out, nil
}

var (
	// bracketRe — «Дубляж [Rus, Amedia]»: вид и пометки в скобках.
	bracketRe = regexp.MustCompile(`^\s*([^\[]*?)\s*\[([^\]]*)\]\s*$`)
	// techRe — пометка в скобках, которая не студия: язык, качество, HDR.
	techRe = regexp.MustCompile(`(?i)^(\+?(rus|ukr|ua|eng|sub|subs)|\d{3,4}p?\+?|[24][kк]|sdr|hdr10\+?|hdr|dv|ac3|hevc|5\.1|atmos)$`)
)

// voiceTitle — как назвать озвучку Filmix человеку: студия из скобок
// («Дубляж [Rus, Amedia]» → «Amedia»), а без неё — вид («Дубляж»).
// Украинская помечается: «… (укр.)».
func voiceTitle(raw string) string {
	s := strings.TrimSpace(raw)
	m := bracketRe.FindStringSubmatch(s)
	if m == nil {
		return s
	}
	kind := strings.TrimSpace(m[1])
	var studio []string
	for _, part := range strings.Split(m[2], ",") {
		part = strings.TrimSpace(part)
		if part != "" && !techRe.MatchString(part) {
			studio = append(studio, part)
		}
	}
	name := kind
	if len(studio) > 0 {
		name = strings.Join(studio, ", ")
	}
	if name == "" {
		name = s
	}
	if ukrainian(raw) {
		name += " (укр.)"
	}
	return name
}

// ukrainian — озвучка на украинском: «Ukr» в пометках. «+UA» — это
// русская с украинской дорожкой в придачу.
func ukrainian(raw string) bool {
	m := bracketRe.FindStringSubmatch(raw)
	if m == nil {
		return false
	}
	for _, part := range strings.Split(m[2], ",") {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "ukr", "ua":
			return true
		}
	}
	return false
}
