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

// CVH — CDNVideoHub, плеер с API на plapi.cdnvideohub.com.
//
// Каталог ключуется номером MyAnimeList (aggr=mali), список серий и озвучек
// отдаётся одним запросом, ссылки — вторым. Видео лежит на CDN OK.ru
// (vdNNN.okcdn.ru) до 1080p, ссылка живёт сутки и подписана под адрес и
// семейство браузера, выдавшего её. Поэтому резолв и выкачка обязаны идти
// одним маршрутом и с одним User-Agent.
type CVH struct {
	c    *Client
	base string
}

func NewCVH(c *Client) *CVH {
	// API плеера: его дёргает каждая открытая страница площадки, и
	// вежливая пауза сайта здесь только тормозит кадры и тикеты.
	c.SetHostGap("plapi.cdnvideohub.com", 150*time.Millisecond)
	return &CVH{c: c, base: "https://plapi.cdnvideohub.com/api/v1/player/sv"}
}

// CVHItem — одно видео: серия одной озвучки.
type CVHItem struct {
	VKID        string
	VoiceStudio string
	VoiceType   string
	Season      int
	Episode     int
}

// Voice — подпись озвучки для человека. У части видео студии нет — плеер
// площадки тогда пишет тип («Субтитры», «Многоголосый»), так же и здесь.
func (i CVHItem) Voice() string {
	if i.VoiceStudio != "" {
		return i.VoiceStudio
	}
	if i.VoiceType != "" {
		return i.VoiceType
	}
	return "Дубляж"
}

// CVHPlaylist — все видео тайтла.
type CVHPlaylist struct {
	TitleName string
	IsSerial  bool
	Items     []CVHItem
}

// Playlist — видео тайтла. pub — номер площадки у CVH, id — номер MAL.
// Тайтла у CVH нет — ErrNotFound (API отвечает 204).
func (c *CVH) Playlist(ctx context.Context, pub, aggr, id string) (CVHPlaylist, error) {
	q := url.Values{"pub": {pub}, "aggr": {aggr}, "id": {id}}
	resp, err := c.c.Get(ctx, c.base+"/playlist?"+q.Encode(), map[string]string{"Accept": "application/json"})
	if err != nil {
		return CVHPlaylist{}, err
	}
	if resp.Status == 204 {
		return CVHPlaylist{}, fmt.Errorf("cvh: %s=%s нет: %w", aggr, id, kernel.ErrNotFound)
	}
	if resp.Status != 200 {
		return CVHPlaylist{}, statusErr("cvh: список", resp.Status)
	}
	return ParseCVHPlaylist(resp.Body)
}

// ParseCVHPlaylist разбирает ответ списка. Номера приходят то числом, то
// строкой — разбираются оба вида.
func ParseCVHPlaylist(body []byte) (CVHPlaylist, error) {
	var raw struct {
		TitleName string `json:"titleName"`
		IsSerial  bool   `json:"isSerial"`
		Items     []struct {
			VKID        json.RawMessage `json:"vkId"`
			VoiceStudio string          `json:"voiceStudio"`
			VoiceType   string          `json:"voiceType"`
			Season      json.RawMessage `json:"season"`
			Episode     json.RawMessage `json:"episode"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return CVHPlaylist{}, fmt.Errorf("cvh: список не разобран: %w", kernel.ErrUnavailable)
	}
	out := CVHPlaylist{TitleName: raw.TitleName, IsSerial: raw.IsSerial}
	for _, it := range raw.Items {
		vk := jsonScalar(it.VKID)
		if n, err := strconv.ParseInt(vk, 10, 64); err != nil || n <= 0 {
			continue
		}
		season, _ := strconv.Atoi(jsonScalar(it.Season))
		episode, _ := strconv.Atoi(jsonScalar(it.Episode))
		out.Items = append(out.Items, CVHItem{
			VKID: vk, VoiceStudio: it.VoiceStudio, VoiceType: it.VoiceType,
			Season: season, Episode: episode,
		})
	}
	return out, nil
}

func jsonScalar(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

// CVHVideo — ссылки одного видео.
type CVHVideo struct {
	Duration int
	Thumb    string
	Stream   Stream
}

// Video — поток видео.
func (c *CVH) Video(ctx context.Context, vkID string) (CVHVideo, error) {
	resp, err := c.c.Get(ctx, c.base+"/video/"+url.PathEscape(vkID), map[string]string{"Accept": "application/json"})
	if err != nil {
		return CVHVideo{}, err
	}
	if resp.Status != 200 {
		return CVHVideo{}, statusErr("cvh: видео", resp.Status)
	}
	return ParseCVHVideo(resp.Body, time.Now())
}

// ParseCVHVideo разбирает ответ видео.
func ParseCVHVideo(body []byte, now time.Time) (CVHVideo, error) {
	var raw struct {
		Duration     int    `json:"duration"`
		FailoverHost string `json:"failoverHost"`
		ThumbURL     string `json:"thumbUrl"`
		Sources      struct {
			HLS       string `json:"hlsUrl"`
			MP4FullHD string `json:"mpegFullHdUrl"`
			MP4High   string `json:"mpegHighUrl"`
			MP4Medium string `json:"mpegMediumUrl"`
			MP4Low    string `json:"mpegLowUrl"`
		} `json:"sources"`
	}
	if err := json.Unmarshal(body, &raw); err != nil || raw.Sources.HLS == "" {
		return CVHVideo{}, fmt.Errorf("cvh: видео без HLS: %w", kernel.ErrUnavailable)
	}
	origins := []string{OriginOf(raw.Sources.HLS)}
	if raw.FailoverHost != "" {
		if o := OriginOf("https://" + raw.FailoverHost); o != origins[0] {
			origins = append(origins, o)
		}
	}
	exp := now.Add(12 * time.Hour)
	if u, err := url.Parse(raw.Sources.HLS); err == nil {
		if ms, err := strconv.ParseInt(u.Query().Get("expires"), 10, 64); err == nil && ms > 0 {
			exp = time.UnixMilli(ms)
		}
	}
	return CVHVideo{
		Duration: raw.Duration,
		Thumb:    raw.ThumbURL,
		Stream: Stream{
			Protocol: "HLS",
			URL:      raw.Sources.HLS,
			// srcAg в подписи: другой UA получает 400, поэтому тот же
			// заголовок обязан ехать и в тикет — шлюз предъявит его CDN.
			Headers:        map[string]string{"User-Agent": UserAgent},
			AllowedOrigins: origins,
			ExpiresAt:      exp,
		},
	}, nil
}

// CVHThumbnail — кадр серии: у первого видео этой серии, озвучка раньше
// субтитров (кадр один и тот же, а видео с субтитрами бывают без превью).
func CVHThumbnail(ctx context.Context, c *CVH, pl CVHPlaylist, episode int, movie bool) (string, error) {
	var subs []CVHItem
	try := func(it CVHItem) (string, bool) {
		v, err := c.Video(ctx, it.VKID)
		if err != nil || v.Thumb == "" {
			return "", false
		}
		return v.Thumb, true
	}
	tried := 0
	for _, it := range pl.Items {
		if !movie && it.Episode != episode {
			continue
		}
		if strings.Contains(strings.ToLower(it.Voice()), "субтитр") {
			subs = append(subs, it)
			continue
		}
		if tried++; tried > 2 {
			break
		}
		if u, ok := try(it); ok {
			return u, nil
		}
	}
	for i, it := range subs {
		if i >= 1 {
			break
		}
		if u, ok := try(it); ok {
			return u, nil
		}
	}
	return "", fmt.Errorf("cvh: кадра серии %d нет: %w", episode, kernel.ErrNotFound)
}
