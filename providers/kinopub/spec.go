package kinopub

import (
	"fmt"
	"os"
	"strings"
	"time"

	kp "github.com/niazlv/kinopub-downloader/pkg/kinopub"

	"github.com/niazleushkin/kino/internal/adapter/providers/source"
	appprov "github.com/niazleushkin/kino/internal/app/provider"
	"github.com/niazleushkin/kino/providers/kinopub/kpauth"
)

// EventAuth — событие Env.Report: сменилось состояние входа, полезная
// нагрузка — appprov.AuthStatus (общее для площадок, source.EventAuth).
const EventAuth = source.EventAuth

func init() {
	source.Register(source.Spec{
		ID: ProviderID, Name: "kinopub", Kind: source.KindGeneral,
		Note: "Фильмы и сериалы по вашей подписке. Нужен вход (ключ или вход по коду); " +
			"обычно нужен VPN.",
		Settings: []source.Setting{
			{Env: "KINOPUB_TOKEN", Label: "Access-токен kinopub", Secret: true,
				Help: "make kinopub-token на машине разработчика или вход по коду в приложении."},
			{Env: "KINOPUB_REFRESH_TOKEN", Label: "Refresh-токен", Secret: true, Advanced: true,
				Help: "Чтобы токен продлевался сам; нужен вместе с ключами клиента."},
			{Env: "KINOPUB_TOKEN_EXPIRES_AT", Label: "Срок токена (RFC 3339)", Advanced: true},
			{Env: "KINOPUB_CLIENT_ID", Label: "Клиент OAuth", Advanced: true},
			{Env: "KINOPUB_CLIENT_SECRET", Label: "Секрет клиента OAuth", Secret: true, Advanced: true},
			{Env: "KINOPUB_TOKEN_FILE", Label: "Файл пары токенов", Advanced: true,
				Help: "Общий файл для core и crawler."},
			{Env: "KINOPUB_API_BASE", Label: "Адрес API", Advanced: true},
			{Env: "KINOPUB_USER_AGENT", Label: "User-Agent", Advanced: true},
		},
		New: newFromEnv,
		// Роли, которые ядро не выводит из имени kinopub (ADR-0018):
		// площадка по умолчанию, источник истории аккаунта, образец написания
		// озвучек; своего MAL не пишет — с аниме её склеивает мост по названиям.
		Default: true, History: true, TitleBridge: true, VoiceNames: true,
		Login: newLoginFromEnv,
	})
}

// newFromEnv — kinopub с хранителем входа (kpauth): пара access/refresh из
// окружения или общего файла, продление заранее и по 401, состояние
// «нужна переавторизация» в журнал и в Env.Report(EventAuth).
//
// Без KINOPUB_TOKEN и файла — сессия из локального хранилища утилиты, как
// при запуске на машине разработчика.
func newFromEnv(env source.Env) (appprov.Provider, error) {
	token, file := env.Setting("KINOPUB_TOKEN"), env.Setting("KINOPUB_TOKEN_FILE")
	if token == "" && !exists(file) {
		p, err := NewFromStoredSession(env.Ctx, env.HTTP)
		if err != nil {
			return nil, fmt.Errorf("провайдер kinopub: %w\nЗадайте KINOPUB_TOKEN либо выполните `make kinopub-token`", err)
		}
		env.Log.Info("провайдер kinopub: сессия из локального хранилища")
		return p, nil
	}
	var expires time.Time
	if v := env.Setting("KINOPUB_TOKEN_EXPIRES_AT"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return nil, fmt.Errorf("KINOPUB_TOKEN_EXPIRES_AT=%q: ждём RFC 3339", v)
		}
		expires = t
	}
	base := env.Setting("KINOPUB_API_BASE")
	if base == "" {
		base = kp.DefaultAPIBase
	}
	ua := env.Setting("KINOPUB_USER_AGENT")
	keeper, err := kpauth.New(env.HTTP, kpauth.Config{
		APIBase: base, UserAgent: ua,
		Access: token, Refresh: env.Setting("KINOPUB_REFRESH_TOKEN"), ExpiresAt: expires,
		ClientID: env.Setting("KINOPUB_CLIENT_ID"), ClientSecret: env.Setting("KINOPUB_CLIENT_SECRET"),
		File: file,
	}, env.Log)
	if err != nil {
		return nil, fmt.Errorf("провайдер kinopub: %w", err)
	}
	if st := keeper.Status(); !st.CanRefresh {
		env.Log.Warn("kinopub: токен не продлевается сам — нет KINOPUB_REFRESH_TOKEN или KINOPUB_CLIENT_ID/SECRET; " +
			"когда он истечёт, админка покажет «нужна переавторизация»")
	}
	go keeper.Run(env.Ctx, time.Minute, func(st kpauth.Status) {
		if env.Report != nil {
			env.Report(EventAuth, authStatus(st))
		}
	})
	return NewWithKeeper(env.HTTP, base, keeper, ua), nil
}

func exists(path string) bool {
	if path = strings.TrimSpace(path); path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

// authStatus — состояние хранителя на языке ядра.
func authStatus(st kpauth.Status) appprov.AuthStatus {
	return appprov.AuthStatus{NeedsReauth: st.NeedsReauth, Since: st.Since, Reason: st.Reason,
		ExpiresAt: st.ExpiresAt, CanRefresh: st.CanRefresh, RefreshedAt: st.RefreshedAt}
}

// newLoginFromEnv — вход в kinopub по коду: секрет клиента —
// KINOPUB_CLIENT_SECRET, куда писать пару — KINOPUB_TOKEN_FILE (тот же файл,
// откуда провайдер её читает). env.HTTP — клиент маршрута kinopub, поэтому
// вход идёт через прокси человека, если он задан.
func newLoginFromEnv(env source.Env) appprov.DeviceLogin {
	base := env.Setting("KINOPUB_API_BASE")
	if base == "" {
		base = kp.DefaultAPIBase
	}
	l, err := NewLogin(env.HTTP, base, env.Setting("KINOPUB_CLIENT_ID"), env.Setting("KINOPUB_CLIENT_SECRET"),
		env.Setting("KINOPUB_USER_AGENT"), env.Setting("KINOPUB_TOKEN_FILE"))
	if err != nil && env.Log != nil {
		env.Log.Warn("kinopub: вход по коду недоступен", "err", err)
	}
	return l
}
