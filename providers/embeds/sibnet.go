package embeds

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

var sibnetSrcRe = regexp.MustCompile(`player\.src\(\[\{src:\s*"([^"]+)"`)

// Sibnet — video.sibnet.ru: обычный MP4 одним файлом.
//
// Страница shell.php даёт относительный адрес /v/…mp4; он открывается только
// со ссылкой на shell и отвечает 302 на узел dvNN.sibnet.ru с подписью и
// сроком (e=). Адрес не привязан к IP (noip=1). Редирект читается здесь,
// а не шлюзом: шлюзу пришлось бы слать Referer площадки на чужой домен.
func Sibnet(ctx context.Context, c *Client, shellURL, referer string) (Stream, error) {
	resp, err := c.Get(ctx, shellURL, map[string]string{"Referer": referer, "Accept": "text/html"})
	if err != nil {
		return Stream{}, err
	}
	if resp.Status != 200 {
		return Stream{}, statusErr("sibnet: shell", resp.Status)
	}
	m := sibnetSrcRe.FindStringSubmatch(resp.Text())
	if m == nil {
		return Stream{}, fmt.Errorf("sibnet: видео удалено или страница изменилась: %w", kernel.ErrNotFound)
	}
	v, err := url.Parse("https://video.sibnet.ru/")
	if err != nil {
		return Stream{}, err
	}
	ref, err := url.Parse(m[1])
	if err != nil {
		return Stream{}, fmt.Errorf("sibnet: адрес %q: %w", m[1], kernel.ErrUnavailable)
	}
	target := v.ResolveReference(ref).String()

	head, err := c.GetNoRedirect(ctx, target, map[string]string{"Referer": resp.URL.String()})
	if err != nil {
		return Stream{}, err
	}
	loc := head.Header.Get("Location")
	if head.Status/100 != 3 || loc == "" {
		return Stream{}, statusErr("sibnet: /v/", head.Status)
	}
	final := absURL(loc)
	exp := time.Now().Add(6 * time.Hour)
	if u, err := url.Parse(final); err == nil {
		if e, err := strconv.ParseInt(u.Query().Get("e"), 10, 64); err == nil && e > time.Now().Unix() {
			exp = time.Unix(e, 0)
		}
	}
	return Stream{
		Protocol:       "PROGRESSIVE",
		URL:            final,
		Headers:        map[string]string{"User-Agent": UserAgent},
		AllowedOrigins: []string{OriginOf(final)},
		ExpiresAt:      exp,
	}, nil
}
