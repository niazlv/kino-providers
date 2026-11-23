package embeds

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

var aniboomParamsRe = regexp.MustCompile(`data-parameters="([^"]+)"`)

// AniBoom — плеер aniboom.one.
//
// Страница iframe открывается только со ссылкой (Referer) площадки, а в
// атрибуте data-parameters лежат адреса HLS и DASH. HLS — fMP4 с отдельной
// аудиодорожкой до 1080p; подписи в адресе нет. Плейлисты сейчас принимают
// любой Referer, но плеер шлёт aniboom.one — так же поступаем и мы, чтобы не
// сломаться, когда проверку включат.
func AniBoom(ctx context.Context, c *Client, embedURL, referer string) (Stream, int, error) {
	resp, err := c.Get(ctx, embedURL, map[string]string{"Referer": referer, "Accept": "text/html"})
	if err != nil {
		return Stream{}, 0, err
	}
	if resp.Status != 200 {
		return Stream{}, 0, statusErr("aniboom: iframe", resp.Status)
	}
	return ParseAniBoom(resp.Text(), time.Now())
}

// ParseAniBoom разбирает страницу iframe; второе значение — длительность, с.
func ParseAniBoom(page string, now time.Time) (Stream, int, error) {
	m := aniboomParamsRe.FindStringSubmatch(page)
	if m == nil {
		return Stream{}, 0, fmt.Errorf("aniboom: нет data-parameters: %w", kernel.ErrUnavailable)
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), &params); err != nil {
		return Stream{}, 0, fmt.Errorf("aniboom: data-parameters: %w", kernel.ErrUnavailable)
	}
	var src string
	for _, key := range []string{"hls", "fallbackHls"} {
		raw, _ := params[key].(string)
		var v struct {
			Src string `json:"src"`
		}
		if raw != "" && raw != "null" && json.Unmarshal([]byte(raw), &v) == nil && v.Src != "" {
			src = v.Src
			break
		}
	}
	if src == "" {
		return Stream{}, 0, fmt.Errorf("aniboom: нет HLS: %w", kernel.ErrUnavailable)
	}
	dur, _ := strconv.Atoi(fmt.Sprint(params["duration"]))
	var heights []int
	if q, err := strconv.Atoi(fmt.Sprint(params["qualityVideo"])); err == nil && q > 0 {
		heights = append(heights, q)
	}
	return Stream{
		Protocol: "HLS",
		URL:      absURL(src),
		Headers: map[string]string{
			"User-Agent": UserAgent,
			"Referer":    "https://aniboom.one/",
			"Origin":     "https://aniboom.one",
		},
		AllowedOrigins: []string{OriginOf(src)},
		// Подписи в адресе нет; срок нужен тикету — берём полсуток.
		ExpiresAt: now.Add(12 * time.Hour),
		Heights:   heights,
	}, dur, nil
}
