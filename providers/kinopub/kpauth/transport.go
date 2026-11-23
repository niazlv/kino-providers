package kpauth

import (
	"io"
	"net/http"
	"strings"
)

// Transport подставляет действующий токен в запросы к API kinopub и
// переживает 401: продлевает (или берёт продлённый соседом) и повторяет
// запрос один раз.
//
// Сделано обёрткой над HTTP, а не правкой клиента библиотеки: клиент
// kinopub-downloader держит токен, заданный при создании, и по замыслу
// никогда не продлевает его сам. Обёртка узнаёт свои запросы по заголовку
// Authorization и хосту API — на CDN и картинки токен не уходит.
func (k *Keeper) Transport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &transport{k: k, base: base}
}

type transport struct {
	k    *Keeper
	base http.RoundTripper
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") == "" || !strings.EqualFold(req.URL.Hostname(), t.k.apiHost) {
		return t.base.RoundTrip(req)
	}
	ctx := req.Context()
	tok := t.k.Token(ctx)
	resp, err := t.base.RoundTrip(withToken(req, tok))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusUnauthorized {
		if resp.StatusCode < 400 {
			t.k.Accepted(tok)
		}
		return resp, nil
	}
	// Тело не повторить — значит, и запрос: отдаём 401 как есть.
	if req.Body != nil && req.GetBody == nil {
		return resp, nil
	}
	fresh, rerr := t.k.Rejected(ctx, tok)
	if rerr != nil || fresh == tok {
		// Продлить не вышло: библиотека увидит 401 и скажет «unauthorized»,
		// а хранитель уже знает, что нужна переавторизация.
		return resp, nil
	}
	drain(resp)
	again := withToken(req, fresh)
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		again.Body = body
	}
	resp, err = t.base.RoundTrip(again)
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		t.k.MarkRejected(fresh)
	case resp.StatusCode < 400:
		t.k.Accepted(fresh)
	}
	return resp, nil
}

func withToken(req *http.Request, tok string) *http.Request {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+tok)
	return r
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
}
