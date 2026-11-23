package kpauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

// fakeKinopub — API и авторизация kinopub в одном сервере: API принимает
// только действующий access-токен, авторизация меняет refresh на новую пару
// и тратит старый refresh (ротация, как у настоящей).
type fakeKinopub struct {
	mu       sync.Mutex
	access   string // действующий
	refresh  string // ещё не потраченный
	n        int
	oauth    int // сколько раз продлевали
	api      int
	oauthErr int // != 0 — авторизация отвечает этим статусом
	reject   bool
	srv      *httptest.Server
}

func newFake(t *testing.T, access, refresh string) *fakeKinopub {
	f := &fakeKinopub{access: access, refresh: refresh}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeKinopub) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case oauthPath:
		f.oauth++
		_ = r.ParseForm()
		switch {
		case f.oauthErr != 0:
			w.WriteHeader(f.oauthErr)
			return
		case f.reject || r.PostForm.Get("refresh_token") != f.refresh ||
			r.PostForm.Get("client_secret") != "secret" || r.PostForm.Get("grant_type") != "refresh_token":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		f.n++
		f.access, f.refresh = fmt.Sprintf("access-%d", f.n), fmt.Sprintf("refresh-%d", f.n)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": f.access, "refresh_token": f.refresh, "expires_in": 86400,
		})
	case "/v1/user":
		f.api++
		if r.Header.Get("Authorization") != "Bearer "+f.access {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"user":{}}`)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeKinopub) counts() (oauth, api int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.oauth, f.api
}

func (f *fakeKinopub) cfg(file string) Config {
	return Config{
		APIBase: f.srv.URL + "/v1", Access: "access-0", Refresh: "refresh-0",
		ClientID: "id", ClientSecret: "secret", File: file,
	}
}

func (f *fakeKinopub) client(k *Keeper) *http.Client {
	return &http.Client{Transport: k.Transport(f.srv.Client().Transport)}
}

// get — запрос, как его делает клиент библиотеки: со своим (возможно,
// протухшим) токеном в заголовке.
func get(t *testing.T, hc *http.Client, base string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, base+"/v1/user", nil)
	req.Header.Set("Authorization", "Bearer stale-from-library")
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func mustKeeper(t *testing.T, f *fakeKinopub, cfg Config) *Keeper {
	t.Helper()
	k, err := New(f.srv.Client(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// Токен протух на стороне площадки: 401 → продление → тот же
// запрос с новым токеном проходит, человек ничего не замечает.
func TestTransport_RenewsOn401AndRetries(t *testing.T) {
	f := newFake(t, "access-0", "refresh-0")
	file := filepath.Join(t.TempDir(), "token.json")
	k := mustKeeper(t, f, f.cfg(file))
	f.mu.Lock()
	f.access = "revoked" // площадка больше не принимает access-0
	f.mu.Unlock()

	if code := get(t, f.client(k), f.srv.URL); code != http.StatusOK {
		t.Fatalf("после продления ответ %d", code)
	}
	if oauth, api := f.counts(); oauth != 1 || api != 2 {
		t.Fatalf("продлений %d, запросов к API %d — ждали 1 и 2", oauth, api)
	}
	st := k.Status()
	if st.NeedsReauth || st.RefreshedAt.IsZero() || st.ExpiresAt.IsZero() {
		t.Fatalf("состояние после продления: %+v", st)
	}
	// Новая пара — в файле: следующий запуск и сосед начнут с неё, а не с
	// потраченного refresh-0.
	b, _ := os.ReadFile(file)
	var onDisk state
	_ = json.Unmarshal(b, &onDisk)
	if onDisk.Access != "access-1" || onDisk.Refresh != "refresh-1" {
		t.Fatalf("в файле %q/%q", onDisk.Access, onDisk.Refresh)
	}
	if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o600 {
		t.Fatalf("права файла %v", fi.Mode().Perm())
	}
}

// Срок известен — продление заранее, без единого 401.
func TestToken_RenewsAheadOfExpiry(t *testing.T) {
	f := newFake(t, "access-0", "refresh-0")
	cfg := f.cfg("")
	cfg.ExpiresAt = time.Now().Add(Lead / 2)
	k := mustKeeper(t, f, cfg)

	if code := get(t, f.client(k), f.srv.URL); code != http.StatusOK {
		t.Fatalf("ответ %d", code)
	}
	if oauth, api := f.counts(); oauth != 1 || api != 1 {
		t.Fatalf("продлений %d, запросов к API %d — ждали 1 и 1 (без 401)", oauth, api)
	}
	// Свежий токен заранее не продлевается.
	get(t, f.client(k), f.srv.URL)
	if oauth, _ := f.counts(); oauth != 1 {
		t.Fatalf("свежий токен продлили ещё раз: %d", oauth)
	}
}

// Ядро и обходчик — два процесса с общим файлом. Продлил один; второй со
// старым токеном получает 401 и берёт пару из файла, а не тратит
// одноразовый refresh ещё раз (иначе авторизация отвергла бы его, и
// площадка упала бы в «нужна переавторизация» на ровном месте).
func TestKeepers_ShareRotationThroughFile(t *testing.T) {
	f := newFake(t, "access-0", "refresh-0")
	file := filepath.Join(t.TempDir(), "token.json")
	core := mustKeeper(t, f, f.cfg(file))
	crawler := mustKeeper(t, f, f.cfg(file))
	f.mu.Lock()
	f.access = "revoked"
	f.mu.Unlock()

	if code := get(t, f.client(core), f.srv.URL); code != http.StatusOK {
		t.Fatalf("ядро: %d", code)
	}
	if code := get(t, f.client(crawler), f.srv.URL); code != http.StatusOK {
		t.Fatalf("обходчик: %d", code)
	}
	if oauth, _ := f.counts(); oauth != 1 {
		t.Fatalf("продлевали %d раз — второй процесс потратил refresh заново", oauth)
	}
	if core.Status().NeedsReauth || crawler.Status().NeedsReauth {
		t.Fatal("ротация соседа приняла вид отказа")
	}
}

// Перезапуск с тем же окружением продолжает цепочку из файла; новый токен
// в окружении (человек перевыпустил вход) — начинает её заново.
func TestNew_FileContinuesChainUntilEnvChanges(t *testing.T) {
	f := newFake(t, "access-0", "refresh-0")
	file := filepath.Join(t.TempDir(), "token.json")
	k := mustKeeper(t, f, f.cfg(file))
	f.mu.Lock()
	f.access = "revoked"
	f.mu.Unlock()
	get(t, f.client(k), f.srv.URL) // → access-1/refresh-1 в файле

	again := mustKeeper(t, f, f.cfg(file))
	if tok := again.Token(context.Background()); tok != "access-1" {
		t.Fatalf("после перезапуска токен %q, ждали продлённый из файла", tok)
	}

	fresh := f.cfg(file)
	fresh.Access, fresh.Refresh = "operator-access", "operator-refresh"
	k3 := mustKeeper(t, f, fresh)
	if tok := k3.Token(context.Background()); tok != "operator-access" {
		t.Fatalf("новый токен из окружения не принят: %q", tok)
	}
}

// Авторизация отвергла refresh — это «нужна переавторизация»: ошибка
// kernel.ErrReauth, состояние с причиной, и мёртвый refresh больше не
// предъявляется. Принятый потом токен состояние снимает.
func TestRejectedRefresh_NeedsReauth(t *testing.T) {
	f := newFake(t, "access-0", "refresh-0")
	file := filepath.Join(t.TempDir(), "token.json")
	k := mustKeeper(t, f, f.cfg(file))
	var seen []Status
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	notified := make(chan struct{}, 8)
	var mu sync.Mutex
	go k.Run(ctx, 10*time.Millisecond, func(st Status) {
		mu.Lock()
		seen = append(seen, st)
		mu.Unlock()
		notified <- struct{}{}
	})
	<-notified // состояние на старте

	f.mu.Lock()
	f.access, f.reject = "revoked", true
	f.mu.Unlock()
	if code := get(t, f.client(k), f.srv.URL); code != http.StatusUnauthorized {
		t.Fatalf("ответ %d, ждали 401 как есть", code)
	}
	_, err := k.Rejected(context.Background(), "access-0")
	if !errors.Is(err, kernel.ErrReauth) || !errors.Is(err, kernel.ErrUnavailable) {
		t.Fatalf("ошибка %v — ждали ErrReauth", err)
	}
	st := k.Status()
	if !st.NeedsReauth || st.Reason == "" || st.Since.IsZero() {
		t.Fatalf("состояние %+v", st)
	}
	if oauth, _ := f.counts(); oauth != 1 {
		t.Fatalf("мёртвый refresh предъявлен %d раз", oauth)
	}
	<-notified
	mu.Lock()
	if last := seen[len(seen)-1]; !last.NeedsReauth {
		t.Fatalf("Run не доложил о переавторизации: %+v", seen)
	}
	mu.Unlock()

	// Сосед по файлу узнаёт об отказе без своего 401.
	other := mustKeeper(t, f, f.cfg(file))
	if !other.Status().NeedsReauth {
		t.Fatal("второй процесс не видит «нужна переавторизация»")
	}

	// Площадка снова принимает access-0 (например, сбой был у неё) — снято.
	f.mu.Lock()
	f.access = "access-0"
	f.mu.Unlock()
	if code := get(t, f.client(k), f.srv.URL); code != http.StatusOK {
		t.Fatalf("ответ %d", code)
	}
	if k.Status().NeedsReauth {
		t.Fatal("принятый токен не снял «нужна переавторизация»")
	}
}

// Продлевать нечем (заимствованная у телефона сессия без refresh) — 401
// сразу «нужна переавторизация», без похода в авторизацию; а заранее, пока
// токен жив, — ещё нет.
func TestNoRefreshToken_401IsReauth(t *testing.T) {
	f := newFake(t, "access-0", "")
	cfg := f.cfg("")
	cfg.Refresh = ""
	cfg.ExpiresAt = time.Now().Add(time.Minute)
	k := mustKeeper(t, f, cfg)
	if k.Status().CanRefresh {
		t.Fatal("без refresh-токена продление включено")
	}
	k.Token(context.Background())
	if k.Status().NeedsReauth {
		t.Fatal("истекающий, но живой токен уже объявлен мёртвым")
	}
	f.mu.Lock()
	f.access = "revoked"
	f.mu.Unlock()
	get(t, f.client(k), f.srv.URL)
	if !k.Status().NeedsReauth {
		t.Fatal("отказ без refresh не стал «нужна переавторизация»")
	}
	if oauth, _ := f.counts(); oauth != 0 {
		t.Fatalf("ходили в авторизацию %d раз без refresh-токена", oauth)
	}
}

// Сбой самой авторизации (её 5xx, сеть) — не приговор: «нужна
// переавторизация» не ставится, а повтор не раньше чем через retryAfter.
func TestTransientOAuthFailure_NotReauth(t *testing.T) {
	f := newFake(t, "access-0", "refresh-0")
	k := mustKeeper(t, f, f.cfg(""))
	f.mu.Lock()
	f.access, f.oauthErr = "revoked", http.StatusBadGateway
	f.mu.Unlock()
	_, err := k.Rejected(context.Background(), "access-0")
	if !errors.Is(err, kernel.ErrUnreachable) || errors.Is(err, kernel.ErrReauth) {
		t.Fatalf("ошибка %v — ждали «не дошли», а не переавторизацию", err)
	}
	if k.Status().NeedsReauth {
		t.Fatal("сбой авторизации принят за отказ")
	}
	k.Rejected(context.Background(), "access-0")
	if oauth, _ := f.counts(); oauth != 1 {
		t.Fatalf("повтор продления раньше паузы: %d", oauth)
	}
}

// Запросы не к API (CDN, картинки) действующий токен не получают и
// продления не запускают — даже с заголовком Authorization.
func TestTransport_LeavesOtherHostsAlone(t *testing.T) {
	f := newFake(t, "access-0", "refresh-0")
	k := mustKeeper(t, f, f.cfg(""))
	var auth string
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer cdn.Close()
	// API слушает 127.0.0.1, «CDN» — тот же сервер под другим именем.
	u, _ := url.Parse(cdn.URL)
	u.Host = "localhost:" + u.Port()
	req, _ := http.NewRequest(http.MethodGet, u.String()+"/seg.ts", nil)
	req.Header.Set("Authorization", "Bearer foreign")
	resp, err := (&http.Client{Transport: k.Transport(nil)}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if auth != "Bearer foreign" {
		t.Fatalf("на чужой хост ушёл заголовок %q", auth)
	}
	if oauth, _ := f.counts(); oauth != 0 {
		t.Fatal("401 чужого хоста запустил продление")
	}
}
