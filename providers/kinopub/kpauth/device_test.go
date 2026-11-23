package kpauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAuth — поддельная авторизация kino.pub: что спросили, что ответить.
type fakeAuth struct {
	mu    sync.Mutex
	forms []url.Values
	paths []string
	uas   []string
	reply func(form url.Values) (status int, body string)
}

func (f *fakeAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(b))
	f.mu.Lock()
	f.forms = append(f.forms, form)
	f.paths = append(f.paths, r.URL.Path)
	f.uas = append(f.uas, r.Header.Get("User-Agent"))
	f.mu.Unlock()
	status, body := f.reply(form)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func newFlow(t *testing.T, secret string, reply func(url.Values) (int, string)) (*DeviceFlow, *fakeAuth) {
	t.Helper()
	fa := &fakeAuth{reply: reply}
	srv := httptest.NewServer(fa)
	t.Cleanup(srv.Close)
	fl, err := NewDeviceFlow(srv.Client(), srv.URL+"/v1", "", secret, "kino-test/1")
	if err != nil {
		t.Fatal(err)
	}
	return fl, fa
}

func TestDeviceStartNeedsSecretAndAsksNothingWithout(t *testing.T) {
	fl, fa := newFlow(t, "", func(url.Values) (int, string) { return 200, `{}` })
	if _, err := fl.Start(context.Background()); !errors.Is(err, ErrNoClientSecret) {
		t.Fatalf("без секрета: %v", err)
	}
	// Без секрета на авторизацию не уходит ни одного запроса.
	if len(fa.forms) != 0 {
		t.Fatalf("запросов без секрета: %d", len(fa.forms))
	}
}

func TestDeviceStartSendsClientAndParsesCode(t *testing.T) {
	fl, fa := newFlow(t, "s3cret", func(form url.Values) (int, string) {
		return 200, `{"code":"dev123","user_code":"ABCD-1234","verification_uri":"https://kino.pub/device",
			"verification_uri_complete":"https://kino.pub/device?code=ABCD-1234","expires_in":300,"interval":0}`
	})
	fl.now = func() time.Time { return time.Unix(1000, 0) }
	dc, err := fl.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if dc.UserCode != "ABCD-1234" || dc.Code != "dev123" || dc.VerificationURIComplete == "" {
		t.Fatalf("%+v", dc)
	}
	// Интервал 0 — как «не сказали»: опрашиваем не чаще, чем раз в 5 с, а не вплотную.
	if dc.Interval != 5*time.Second {
		t.Errorf("интервал %v", dc.Interval)
	}
	if !dc.ExpiresAt.Equal(time.Unix(1300, 0)) {
		t.Errorf("срок %v", dc.ExpiresAt)
	}
	f := fa.forms[0]
	if f.Get("grant_type") != "device_code" || f.Get("client_id") != "android" || f.Get("client_secret") != "s3cret" {
		t.Errorf("форма: %v", f)
	}
	// Авторизация живёт в корне хоста, а не под /v1 API.
	if fa.paths[0] != "/oauth2/device" {
		t.Errorf("путь %q", fa.paths[0])
	}
	if fa.uas[0] != "kino-test/1" {
		t.Errorf("User-Agent %q", fa.uas[0])
	}
}

func TestDevicePollStates(t *testing.T) {
	cases := []struct {
		name string
		body string
		code int
		want error
	}{
		{"ждём подтверждения", `{"error":"authorization_pending"}`, 400, ErrDevicePending},
		{"просят реже", `{"error":"slow_down"}`, 400, ErrDeviceSlowDown},
		{"код истёк", `{"error":"expired_token"}`, 400, ErrDeviceExpired},
		{"отклонили", `{"error":"access_denied"}`, 400, ErrDeviceDenied},
		{"секрет неверный", `{"error":"invalid_client"}`, 401, ErrClientRejected},
	}
	for _, c := range cases {
		fl, _ := newFlow(t, "x", func(url.Values) (int, string) { return c.code, c.body })
		if _, err := fl.Poll(context.Background(), "dev"); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, ждали %v", c.name, err, c.want)
		}
	}
	// Неизвестный код ошибки — ошибка с этим кодом, а не тихое «ждём».
	fl, _ := newFlow(t, "x", func(url.Values) (int, string) { return 400, `{"error":"что-то_новое"}` })
	_, err := fl.Poll(context.Background(), "dev")
	if err == nil || errors.Is(err, ErrDevicePending) || !strings.Contains(err.Error(), "что-то_новое") {
		t.Errorf("неизвестная ошибка: %v", err)
	}
}

func TestDevicePollIssuesPair(t *testing.T) {
	fl, fa := newFlow(t, "x", func(form url.Values) (int, string) {
		return 200, `{"access_token":"AT","refresh_token":"RT","expires_in":3600}`
	})
	fl.now = func() time.Time { return time.Unix(5000, 0) }
	p, err := fl.Poll(context.Background(), "devcode")
	if err != nil || p.Access != "AT" || p.Refresh != "RT" || !p.ExpiresAt.Equal(time.Unix(8600, 0)) {
		t.Fatalf("%+v %v", p, err)
	}
	if fa.forms[0].Get("grant_type") != "device_token" || fa.forms[0].Get("code") != "devcode" {
		t.Errorf("форма опроса: %v", fa.forms[0])
	}
}

// Главное: пара, записанная входом, подхватывается хранителем БЕЗ токена в
// окружении — и хранитель сам её продлевает. Своя сессия продлевается; чужую
// (импортированную из приложения) продлевать нельзя, и до неё дело не доходит.
func TestWrittenSessionIsPickedUpAndRefreshedByKeeper(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sub", "kinopub-session.json")
	now := time.Unix(10_000, 0)
	if HasSession(file) {
		t.Fatal("файла ещё нет, а сессия есть")
	}
	// Пара почти истекла: хранитель обязан продлить её при первом же обращении.
	if err := WriteSession(file, Pair{Access: "old-at", Refresh: "old-rt", ExpiresAt: now.Add(5 * time.Minute)}, now); err != nil {
		t.Fatal(err)
	}
	if !HasSession(file) {
		t.Fatal("записали, а сессии нет")
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("права файла токена: %v %v", st, err)
	}

	refreshed := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(b))
		if form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "old-rt" ||
			form.Get("client_id") != "android" || form.Get("client_secret") != "s3cret" {
			t.Errorf("продление: %v", form)
		}
		refreshed++
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "new-at", "refresh_token": "new-rt", "expires_in": 86400})
	}))
	defer srv.Close()

	k, err := New(srv.Client(), Config{
		APIBase: srv.URL + "/v1", ClientID: DefaultClientID, ClientSecret: "s3cret", File: file,
	}, nil) // Access пуст: пара берётся из файла
	if err != nil {
		t.Fatalf("хранитель не поднялся из файла входа: %v", err)
	}
	k.now = func() time.Time { return now }
	if st := k.Status(); !st.CanRefresh {
		t.Fatal("хранитель из файла входа не умеет продлевать")
	}
	if tok := k.Token(context.Background()); tok != "new-at" {
		t.Fatalf("токен после продления %q", tok)
	}
	if refreshed != 1 {
		t.Fatalf("продлений %d", refreshed)
	}
	// Новая пара — в файле: перезапуск движка продолжит с неё, а не с протухшей.
	var st state
	b, _ := os.ReadFile(file)
	_ = json.Unmarshal(b, &st)
	if st.Access != "new-at" || st.Refresh != "new-rt" {
		t.Errorf("файл после продления: %+v", st)
	}
}

func TestRemoveSessionIsLogout(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s.json")
	_ = WriteSession(file, Pair{Access: "a"}, time.Now())
	_ = os.WriteFile(file+".lock", nil, 0o600)
	if err := RemoveSession(file); err != nil {
		t.Fatal(err)
	}
	if HasSession(file) {
		t.Error("после выхода сессия осталась")
	}
	if _, err := os.Stat(file + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Error("файл блокировки остался")
	}
	// Выход без входа — не ошибка.
	if err := RemoveSession(file); err != nil {
		t.Errorf("повторный выход: %v", err)
	}
}
