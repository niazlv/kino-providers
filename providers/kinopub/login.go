package kinopub

// Вход в kinopub по коду (appprov.DeviceLogin) — для локального движка, где
// аккаунт заводит сам человек. Авторизация — device flow kino.pub
// (kpauth.DeviceFlow); выданная пара кладётся в файл хранителя — тот же,
// откуда провайдер берёт токен и где его продлевает. После входа движок
// перезапускается, чтобы провайдер поднялся с этим файлом.
//
// Секрет OAuth-клиента даёт человек (KINOPUB_CLIENT_SECRET): у kino.pub нет
// публичного клиента, а зашивать чужой секрет мы не вправе. Нет секрета —
// входа нет, остаётся ключ руками.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	appprov "github.com/niazleushkin/kino/internal/app/provider"
	"github.com/niazleushkin/kino/providers/kinopub/kpauth"
)

// deviceFlow — то, что входу нужно от kpauth.DeviceFlow (и что подменяет тест).
type deviceFlow interface {
	Start(ctx context.Context) (kpauth.DeviceCode, error)
	Poll(ctx context.Context, code string) (kpauth.Pair, error)
}

// Login — вход в kinopub по коду.
type Login struct {
	flow deviceFlow // nil — секрета нет, входить нечем
	file string
	now  func() time.Time
}

var _ appprov.DeviceLogin = (*Login)(nil)

// NewLogin собирает вход. hc — клиент маршрута площадки (nil — маршрута нет);
// без секрета, файла или клиента вход есть, но не готов (Ready() == false):
// статус всё равно скажет, вошёл ли человек раньше. Ошибка — клиент
// авторизации не собрался; вход тогда тоже не готов, а причину стоит
// записать в журнал.
func NewLogin(hc *http.Client, apiBase, clientID, secret, userAgent, file string) (*Login, error) {
	l := &Login{file: file, now: time.Now}
	if hc == nil || secret == "" || file == "" {
		return l, nil
	}
	f, err := kpauth.NewDeviceFlow(hc, apiBase, clientID, secret, userAgent)
	if err != nil {
		return l, err
	}
	l.flow = f
	return l, nil
}

func (l *Login) Site() string { return "kino.pub" }

func (l *Login) Ready() bool { return l.flow != nil && l.file != "" }

func (l *Login) HasSession() bool { return kpauth.HasSession(l.file) }

func (l *Login) Start(ctx context.Context) (appprov.DeviceCode, error) {
	if !l.Ready() {
		return appprov.DeviceCode{}, appprov.ErrLoginNotConfigured
	}
	dc, err := l.flow.Start(ctx)
	if err != nil {
		return appprov.DeviceCode{}, loginErr(err)
	}
	return appprov.DeviceCode{
		Code: dc.Code, UserCode: dc.UserCode,
		VerificationURI: dc.VerificationURI, VerificationURIComplete: dc.VerificationURIComplete,
		ExpiresAt: dc.ExpiresAt, Interval: dc.Interval,
	}, nil
}

func (l *Login) Poll(ctx context.Context, code string) error {
	if !l.Ready() {
		return appprov.ErrLoginNotConfigured
	}
	pair, err := l.flow.Poll(ctx, code)
	if err != nil {
		return loginErr(err)
	}
	if err := kpauth.WriteSession(l.file, pair, l.now()); err != nil {
		return fmt.Errorf("%w: %v", appprov.ErrLoginSave, err)
	}
	return nil
}

func (l *Login) Logout() error { return kpauth.RemoveSession(l.file) }

// loginErr переводит ответы авторизации kino.pub на язык ядра. Остальное
// (сбой связи) — как есть: код ещё жив, ядро опросит снова.
func loginErr(err error) error {
	for _, m := range []struct{ from, to error }{
		{kpauth.ErrDevicePending, appprov.ErrLoginPending},
		{kpauth.ErrDeviceSlowDown, appprov.ErrLoginSlowDown},
		{kpauth.ErrDeviceExpired, appprov.ErrLoginExpired},
		{kpauth.ErrDeviceDenied, appprov.ErrLoginDenied},
		{kpauth.ErrClientRejected, appprov.ErrLoginRejected},
		{kpauth.ErrNoClientSecret, appprov.ErrLoginNotConfigured},
	} {
		if errors.Is(err, m.from) {
			return m.to
		}
	}
	return err
}
