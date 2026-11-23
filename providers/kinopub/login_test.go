package kinopub

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	appprov "github.com/niazleushkin/kino/internal/app/provider"
	"github.com/niazleushkin/kino/providers/kinopub/kpauth"
)

type fakeFlow struct {
	poll error
	dc   kpauth.DeviceCode
}

func (f *fakeFlow) Start(context.Context) (kpauth.DeviceCode, error) { return f.dc, nil }

func (f *fakeFlow) Poll(context.Context, string) (kpauth.Pair, error) {
	if f.poll != nil {
		return kpauth.Pair{}, f.poll
	}
	return kpauth.Pair{Access: "AT", Refresh: "RT"}, nil
}

func newTestLogin(t *testing.T, f *fakeFlow) *Login {
	t.Helper()
	return &Login{flow: f, file: filepath.Join(t.TempDir(), "kp", "session.json"),
		now: func() time.Time { return time.Unix(100_000, 0) }}
}

// Без секрета, файла или маршрута вход есть, но не готов — и не начинается.
func TestLoginNotReadyWithoutSecretOrFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s.json")
	for name, args := range map[string][3]string{
		"без секрета": {"", file, "ok"},
		"без файла":   {"secret", "", "ok"},
		"без клиента": {"secret", file, ""},
	} {
		var hc *http.Client
		if args[2] != "" {
			hc = &http.Client{}
		}
		l, err := NewLogin(hc, "https://api.example", "android", args[0], "", args[1])
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if l.Ready() {
			t.Errorf("%s: вход «готов»", name)
		}
		if _, err := l.Start(context.Background()); !errors.Is(err, appprov.ErrLoginNotConfigured) {
			t.Errorf("%s: Start = %v", name, err)
		}
	}
}

// Удачный опрос кладёт пару в файл хранителя; выход его стирает.
func TestLoginWritesSessionAndLogoutClears(t *testing.T) {
	l := newTestLogin(t, &fakeFlow{})
	if l.HasSession() {
		t.Fatal("сессия до входа")
	}
	if err := l.Poll(context.Background(), "code"); err != nil {
		t.Fatal(err)
	}
	if !l.HasSession() {
		t.Fatal("вход выполнен, а пары в файле нет")
	}
	if err := l.Logout(); err != nil || l.HasSession() {
		t.Fatalf("выход: %v, сессия %v", err, l.HasSession())
	}
}

// Ответы авторизации kino.pub переводятся на язык ядра; сбой связи — как есть.
func TestLoginMapsDeviceErrors(t *testing.T) {
	net := errors.New("connection reset")
	for from, want := range map[error]error{
		kpauth.ErrDevicePending:  appprov.ErrLoginPending,
		kpauth.ErrDeviceSlowDown: appprov.ErrLoginSlowDown,
		kpauth.ErrDeviceExpired:  appprov.ErrLoginExpired,
		kpauth.ErrDeviceDenied:   appprov.ErrLoginDenied,
		kpauth.ErrClientRejected: appprov.ErrLoginRejected,
		net:                      net,
	} {
		l := newTestLogin(t, &fakeFlow{poll: from})
		if err := l.Poll(context.Background(), "code"); !errors.Is(err, want) {
			t.Errorf("%v → %v, ждали %v", from, err, want)
		}
		if l.HasSession() {
			t.Errorf("%v: сессия записалась", from)
		}
	}
}
