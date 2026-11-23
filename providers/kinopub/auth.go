package kinopub

import (
	"net/http"

	kp "github.com/niazlv/kinopub-downloader/pkg/kinopub"

	"github.com/niazleushkin/kino/providers/kinopub/kpauth"
)

// NewWithKeeper собирает провайдера, чей токен держит kpauth: продлевает
// заранее и по 401, а отказ, который не лечится сам, превращает в «нужна
// переавторизация» (kernel.ErrReauth).
func NewWithKeeper(httpClient *http.Client, apiBase string, keeper *kpauth.Keeper, userAgent string) *Provider {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	hc := *httpClient
	hc.Transport = keeper.Transport(httpClient.Transport)
	opts := []kp.Option{}
	if userAgent != "" {
		opts = append(opts, kp.WithUserAgent(userAgent))
	}
	// Токен в клиенте — только метка «это запрос к API»: транспорт его
	// заменит действующим.
	return New(kp.New(&hc, apiBase, "managed-by-kpauth", opts...))
}
