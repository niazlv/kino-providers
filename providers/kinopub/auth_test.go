package kinopub

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/niazleushkin/kino/internal/domain/kernel"
	"github.com/niazleushkin/kino/providers/kinopub/kpauth"
)

// Сквозь провайдера: клиент библиотеки создан со старым токеном, площадка
// его уже не принимает. Провайдер продлевает вход и отдаёт тайтл; когда
// продлевать нечем — отказ доходит до плеера как kernel.ErrReauth.
func TestProvider_ExpiredTokenRenewsOrSaysReauth(t *testing.T) {
	var mu sync.Mutex
	valid, refreshOK := "fresh", true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/oauth2/device":
			if !refreshOK {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"fresh","refresh_token":"r2","expires_in":86400}`)
		case "/v1/items/7":
			if r.Header.Get("Authorization") != "Bearer "+valid {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"status":200,"item":{"id":7,"title":"Тайтл","type":"movie"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	keeper, err := kpauth.New(srv.Client(), kpauth.Config{
		APIBase: srv.URL + "/v1", Access: "stale", Refresh: "r1", ClientID: "id", ClientSecret: "s",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := NewWithKeeper(srv.Client(), srv.URL+"/v1", keeper, "")
	it, err := p.item(context.Background(), "7")
	if err != nil || it.ID != 7 {
		t.Fatalf("тайтл %+v, ошибка %v", it, err)
	}

	// Вход отозван целиком: и токен, и refresh.
	mu.Lock()
	valid, refreshOK = "other", false
	mu.Unlock()
	p.items = newItemCache()
	_, err = p.item(context.Background(), "7")
	if !errors.Is(err, kernel.ErrReauth) {
		t.Fatalf("ошибка %v — ждали «нужна переавторизация»", err)
	}
	if !keeper.Status().NeedsReauth {
		t.Fatal("хранитель не знает о переавторизации")
	}
}
