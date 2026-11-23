package kpauth

// Вход по коду (OAuth2 device flow): «введите код на другом экране». Так у
// приложения появляется СВОЯ сессия kino.pub — отдельный слот устройства в
// аккаунте человека — вместо заимствованной у официального приложения: такую
// сессию хранитель вправе продлевать (продление чужой сбросило бы вход самого
// приложения).
//
// У kino.pub нет публичного OAuth-клиента: вход идёт с client_id и секретом
// официального Android-приложения. Секрет здесь нигде не зашит и зашит быть не
// должен — его даёт человек (достаёт из установленного приложения), и только он
// решает, занимать ли слот устройства в своём аккаунте.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultClientID — публичная половина пары клиента (секрет у человека).
const DefaultClientID = "android"

var (
	// ErrDevicePending — код ещё не подтверждён: нормальный ответ почти весь вход.
	ErrDevicePending = errors.New("kpauth: код ещё не подтверждён")
	// ErrDeviceSlowDown — авторизация просит опрашивать реже.
	ErrDeviceSlowDown = errors.New("kpauth: просят опрашивать реже")
	// ErrDeviceExpired — код истёк, нужен новый.
	ErrDeviceExpired = errors.New("kpauth: код истёк")
	// ErrDeviceDenied — человек отклонил вход.
	ErrDeviceDenied = errors.New("kpauth: вход отклонён")
	// ErrClientRejected — клиент не признан (неверный id или секрет).
	ErrClientRejected = errors.New("kpauth: клиент не признан — проверьте секрет")
	// ErrNoClientSecret — секрета нет: входить нечем.
	ErrNoClientSecret = errors.New("kpauth: нет секрета OAuth-клиента")
)

// DeviceCode — начатый вход: что показать человеку и чем опрашивать.
type DeviceCode struct {
	// Code — секретный код опроса; человеку не показывается.
	Code string
	// UserCode — короткий код, который человек вводит на странице.
	UserCode string
	// VerificationURI — где человек подтверждает вход.
	VerificationURI string
	// VerificationURIComplete — та же страница с уже вписанным кодом, если
	// авторизация её даёт: удобнее для QR и кнопки «открыть».
	VerificationURIComplete string
	// Interval — как часто опрашивать.
	Interval time.Duration
	// ExpiresAt — когда код перестанет приниматься.
	ExpiresAt time.Time
}

// Pair — выданная сессия.
type Pair struct {
	Access    string
	Refresh   string
	ExpiresAt time.Time
}

const (
	defaultDeviceInterval = 5 * time.Second
	minDeviceInterval     = time.Second
	defaultDeviceTTL      = 10 * time.Minute
)

// DeviceFlow говорит с авторизацией kino.pub.
type DeviceFlow struct {
	hc           *http.Client
	oauthURL     string
	clientID     string
	clientSecret string
	ua           string
	now          func() time.Time
}

// NewDeviceFlow — apiBase та же, что у провайдера: авторизация живёт в корне её
// хоста. Секрет может быть пуст — тогда Start откажет ErrNoClientSecret.
func NewDeviceFlow(hc *http.Client, apiBase, clientID, clientSecret, userAgent string) (*DeviceFlow, error) {
	u, err := url.Parse(strings.TrimSpace(apiBase))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("kpauth: адрес API %q", apiBase)
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	if clientID == "" {
		clientID = DefaultClientID
	}
	return &DeviceFlow{
		hc: hc, oauthURL: u.Scheme + "://" + u.Host + oauthPath, clientID: clientID,
		clientSecret: clientSecret, ua: userAgent, now: time.Now,
	}, nil
}

// Start просит у авторизации новый код для показа человеку.
func (f *DeviceFlow) Start(ctx context.Context) (DeviceCode, error) {
	if f.clientSecret == "" {
		return DeviceCode{}, ErrNoClientSecret
	}
	var r struct {
		Code                    string `json:"code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int    `json:"expires_in"`
		Interval                int    `json:"interval"`
	}
	if err := f.post(ctx, url.Values{
		"grant_type":    {"device_code"},
		"client_id":     {f.clientID},
		"client_secret": {f.clientSecret},
	}, &r); err != nil {
		return DeviceCode{}, err
	}
	if r.Code == "" || r.UserCode == "" {
		return DeviceCode{}, errors.New("kpauth: авторизация не выдала код")
	}
	interval := time.Duration(r.Interval) * time.Second
	if interval < minDeviceInterval {
		interval = defaultDeviceInterval
	}
	ttl := time.Duration(r.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = defaultDeviceTTL
	}
	return DeviceCode{
		Code: r.Code, UserCode: r.UserCode,
		VerificationURI: r.VerificationURI, VerificationURIComplete: r.VerificationURIComplete,
		Interval: interval, ExpiresAt: f.now().Add(ttl),
	}, nil
}

// Poll — один опрос. ErrDevicePending — ждать дальше, ErrDeviceSlowDown —
// ждать и опрашивать реже; остальное окончательно.
func (f *DeviceFlow) Poll(ctx context.Context, code string) (Pair, error) {
	var r struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := f.post(ctx, url.Values{
		"grant_type":    {"device_token"},
		"client_id":     {f.clientID},
		"client_secret": {f.clientSecret},
		"code":          {code},
	}, &r); err != nil {
		return Pair{}, err
	}
	if r.AccessToken == "" {
		return Pair{}, errors.New("kpauth: авторизация не выдала access-токен")
	}
	p := Pair{Access: r.AccessToken, Refresh: r.RefreshToken}
	if r.ExpiresIn > 0 {
		p.ExpiresAt = f.now().Add(time.Duration(r.ExpiresIn) * time.Second)
	}
	return p, nil
}

// post шлёт форму и разбирает ответ. Состояние входа авторизация сообщает
// полем error и статусом не 2xx, поэтому тело читается раньше статуса.
func (f *DeviceFlow) post(ctx context.Context, form url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, oauthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.oauthURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if f.ua != "" {
		req.Header.Set("User-Agent", f.ua)
	}
	resp, err := f.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return err
	}
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return mapDeviceError(e.Error)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("kpauth: авторизация ответила HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("kpauth: разбор ответа авторизации: %w", err)
	}
	return nil
}

func mapDeviceError(code string) error {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "authorization_pending":
		return ErrDevicePending
	case "slow_down":
		return ErrDeviceSlowDown
	case "expired_token", "code_expired":
		return ErrDeviceExpired
	case "access_denied":
		return ErrDeviceDenied
	case "invalid_client", "unauthorized_client":
		return ErrClientRejected
	default:
		return fmt.Errorf("kpauth: авторизация отказала: %s", code)
	}
}

// WriteSession кладёт выданную пару в файл хранителя. Seed пуст: цепочка
// начинается с файла, а не с пары из окружения, — хранитель подхватит её сам и
// дальше продлит.
func WriteSession(file string, p Pair, now time.Time) error {
	if file == "" {
		return errors.New("kpauth: не задан файл токена")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return fmt.Errorf("kpauth: каталог файла токена: %w", err)
	}
	return writeStateFile(file, state{
		Access: p.Access, Refresh: p.Refresh, ExpiresAt: p.ExpiresAt, SavedAt: now,
	})
}

// HasSession — в файле лежит пара с access-токеном.
func HasSession(file string) bool {
	if file == "" {
		return false
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	var st state
	return json.Unmarshal(b, &st) == nil && st.Access != ""
}

// RemoveSession стирает файл пары (и файл блокировки): выход.
func RemoveSession(file string) error {
	if file == "" {
		return nil
	}
	var first error
	for _, f := range []string{file, file + ".lock"} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}
