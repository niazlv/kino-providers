// Package kpauth держит вход в kinopub живым: пару access/refresh, её
// продление и честное «нужна переавторизация», когда продлить нельзя.
//
// Зачем отдельно. Голый access-токен из KINOPUB_TOKEN рано или поздно
// протухает: обходчик молча пишет в журнал «unauthorized», а люди узнают об
// этом по неиграющим сериям. Поэтому токен продлевается сам (заранее и по
// 401), а отказ, который сам не лечится, становится состоянием, видным в
// админке и в плеере.
//
// Хранилище. Ядро и обходчик — разные процессы, а refresh-токен kinopub
// одноразовый: продлил один — у второго на руках потраченный. Поэтому пара
// живёт в одном файле на общем томе (KINOPUB_TOKEN_FILE), продление идёт под
// файловой блокировкой, и тот, кто пришёл вторым, сначала перечитывает файл:
// если токен уже сменили, он берёт новый, а не продлевает ещё раз. Без файла
// всё работает в памяти процесса — годится для локального запуска, но после
// перезапуска цепочка начнётся с токена из окружения, возможно уже
// потраченного.
//
// Продлевать можно только собственную сессию (kinopub login --qr): токен,
// заимствованный у приложения на телефоне, при ротации разлогинил бы
// телефон. У такой сессии нет refresh-токена в экспорте, и хранитель тогда
// только сообщает об отказе.
//
// Сам запрос продления повторяет kinopubauth.Refresh из kinopub-downloader:
// тот пакет внутренний и снаружи модуля не импортируется.
package kpauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/niazleushkin/kino/internal/domain/kernel"
)

const (
	// Lead — насколько заранее продлевать: обход не должен узнавать о
	// протухании из середины, а человек — посреди серии.
	Lead = 30 * time.Minute
	// retryAfter — пауза после сбоя самого продления (сеть, 5xx): иначе
	// каждый запрос к площадке стучался бы в лежащую авторизацию.
	retryAfter = time.Minute
	// oauthTimeout — потолок одного обмена с авторизацией.
	oauthTimeout = 20 * time.Second
	// oauthPath — продление живёт в корне сервиса, а не под /v1.
	oauthPath = "/oauth2/device"
	maxBody   = 1 << 20
)

// Config — с чего начать. Значения приходят из окружения.
type Config struct {
	// APIBase — база JSON API; авторизация — в корне того же хоста.
	APIBase   string
	UserAgent string

	Access    string
	Refresh   string
	ExpiresAt time.Time

	// ClientID и ClientSecret — ключи OAuth-клиента, которым выдана
	// сессия: без них refresh-токен не предъявить.
	ClientID     string
	ClientSecret string

	// File — общий файл пары; пусто — только память процесса.
	File string
}

// Status — состояние входа без секретов: для журнала и админки.
type Status struct {
	NeedsReauth bool
	Since       time.Time
	Reason      string
	ExpiresAt   time.Time
	// CanRefresh — есть чем продлевать: refresh-токен и ключи клиента.
	CanRefresh  bool
	RefreshedAt time.Time
}

// state — то, что лежит в файле.
type state struct {
	Access      string    `json:"access"`
	Refresh     string    `json:"refresh,omitempty"`
	ExpiresAt   time.Time `json:"expires_at,omitzero"`
	RefreshedAt time.Time `json:"refreshed_at,omitzero"`
	SavedAt     time.Time `json:"saved_at,omitzero"`
	// Seed — отпечаток пары из окружения, от которой пошла цепочка. Сменил
	// человек KINOPUB_TOKEN — сменился и отпечаток, и файл начинается
	// заново, а не продолжает старую, уже мёртвую цепочку.
	Seed string `json:"seed"`
	// DeadRefresh — отпечаток refresh-токена, который авторизация уже
	// отвергла: предъявлять его снова бессмысленно.
	DeadRefresh  string    `json:"dead_refresh,omitempty"`
	ReauthSince  time.Time `json:"reauth_since,omitzero"`
	ReauthReason string    `json:"reauth_reason,omitempty"`
}

// Keeper — хранитель входа. Нулевое значение не годится: New.
type Keeper struct {
	hc           *http.Client
	oauthURL     string
	apiHost      string
	ua           string
	clientID     string
	clientSecret string
	file         string
	log          *slog.Logger
	now          func() time.Time

	// mu — и состояние, и очередь продлений внутри процесса: второй
	// продлевающий ждёт первого и получает его результат.
	mu      sync.Mutex
	st      state
	fileMod time.Time
	retryAt time.Time

	kick chan struct{}
}

// New поднимает хранителя: из файла, если цепочка в нём продолжает пару из
// окружения, иначе — из окружения (и сразу пишет файл).
func New(hc *http.Client, cfg Config, log *slog.Logger) (*Keeper, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	u, err := url.Parse(strings.TrimSpace(cfg.APIBase))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("kpauth: адрес API %q", cfg.APIBase)
	}
	k := &Keeper{
		hc: hc, oauthURL: u.Scheme + "://" + u.Host + oauthPath, apiHost: u.Hostname(),
		ua: cfg.UserAgent, clientID: cfg.ClientID, clientSecret: cfg.ClientSecret,
		file: cfg.File, log: log, now: time.Now, kick: make(chan struct{}, 1),
	}
	seed := ""
	if cfg.Access != "" {
		seed = fingerprint(cfg.Access + "\x00" + cfg.Refresh)
	}
	if k.file != "" {
		if err := os.MkdirAll(filepath.Dir(k.file), 0o700); err != nil {
			return nil, fmt.Errorf("kpauth: каталог файла токена: %w", err)
		}
		unlock, err := k.lockFile()
		if err != nil {
			return nil, err
		}
		defer unlock()
		if st, mod, err := k.readFile(); err == nil && st.Access != "" && (seed == "" || st.Seed == seed) {
			k.st, k.fileMod = st, mod
			log.Info("kinopub: токен из файла", "file", k.file, "expires", st.ExpiresAt, "can_refresh", k.canRefreshLocked())
			return k, nil
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Warn("kinopub: файл токена не прочитан — начну с окружения", "file", k.file, "err", err)
		}
	}
	if cfg.Access == "" {
		return nil, errors.New("kpauth: нет токена ни в окружении, ни в файле")
	}
	k.st = state{Access: cfg.Access, Refresh: cfg.Refresh, ExpiresAt: cfg.ExpiresAt, Seed: seed}
	if err := k.saveLocked(); err != nil {
		return nil, err
	}
	log.Info("kinopub: токен из окружения", "expires", cfg.ExpiresAt, "can_refresh", k.canRefreshLocked(), "file", k.file)
	return k, nil
}

// Token — действующий access-токен; истекающий продлевается заранее.
func (k *Keeper) Token(ctx context.Context) string {
	k.mu.Lock()
	k.reloadLocked()
	tok, exp := k.st.Access, k.st.ExpiresAt
	// Мёртвый refresh и отложенный повтор отсекаются здесь, без файловой
	// блокировки: Token зовётся на каждый запрос к площадке.
	can := k.canRefreshLocked() && fingerprint(k.st.Refresh) != k.st.DeadRefresh && !k.now().Before(k.retryAt)
	k.mu.Unlock()
	if can && !exp.IsZero() && k.now().Add(Lead).After(exp) {
		if fresh, err := k.renew(ctx, tok, "скоро истекает", false); err == nil {
			return fresh
		}
	}
	return tok
}

// Rejected — площадка отвергла used. Отдаёт токен, с которым стоит
// повторить: свежий от соседа или только что продлённый. Ошибка с
// kernel.ErrReauth — продлить нельзя, нужен человек.
func (k *Keeper) Rejected(ctx context.Context, used string) (string, error) {
	return k.renew(ctx, used, "токен отвергнут", true)
}

// Accepted — площадка приняла used: если висело «нужна переавторизация»,
// оно снято. Зовётся на каждый удачный ответ, поэтому дёшево.
func (k *Keeper) Accepted(used string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.st.ReauthSince.IsZero() || used != k.st.Access {
		return
	}
	k.clearReauthLocked()
	k.log.Info("kinopub: токен снова принят")
	_ = k.saveLocked()
}

// Status — состояние без секретов.
func (k *Keeper) Status() Status {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.reloadLocked()
	return k.statusLocked()
}

func (s Status) same(o Status) bool {
	return s.NeedsReauth == o.NeedsReauth && s.Reason == o.Reason && s.Since.Equal(o.Since) &&
		s.ExpiresAt.Equal(o.ExpiresAt) && s.CanRefresh == o.CanRefresh && s.RefreshedAt.Equal(o.RefreshedAt)
}

func (k *Keeper) statusLocked() Status {
	return Status{
		NeedsReauth: !k.st.ReauthSince.IsZero(),
		Since:       k.st.ReauthSince,
		Reason:      k.st.ReauthReason,
		ExpiresAt:   k.st.ExpiresAt,
		CanRefresh:  k.canRefreshLocked(),
		RefreshedAt: k.st.RefreshedAt,
	}
}

// Run — фоновый уход: продление к сроку, даже когда к площадке никто не
// ходит, и доклад fn о каждой смене состояния (и один раз на старте) —
// в том числе о той, что заметил другой процесс и записал в файл.
// Продление — тоже смена: у админки новый срок.
func (k *Keeper) Run(ctx context.Context, every time.Duration, fn func(Status)) {
	var last *Status
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		st := k.Status()
		if st.CanRefresh && !st.ExpiresAt.IsZero() && k.now().Add(Lead).After(st.ExpiresAt) {
			k.Token(ctx)
			st = k.Status()
		}
		if fn != nil && (last == nil || !last.same(st)) {
			fn(st)
		}
		last = &st
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-k.kick:
		}
	}
}

// renew продлевает пару, если used всё ещё действующий; иначе отдаёт уже
// действующий — его продлил сосед по процессу или по файлу.
//
// rejected — повод: площадка отвергла токен. Только тогда невозможность
// продлить — «нужна переавторизация»; заранее — ещё нет, токен пока жив.
func (k *Keeper) renew(ctx context.Context, used, why string, rejected bool) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	unlock, err := k.lockFile()
	if err != nil {
		return "", err
	}
	defer unlock()
	k.reloadLocked()
	if k.st.Access != used && k.st.Access != "" {
		return k.st.Access, nil
	}
	if !k.canRefreshLocked() {
		if rejected {
			k.markReauthLocked("токен отвергнут, а продлевать нечем: нет KINOPUB_REFRESH_TOKEN или ключей клиента")
		}
		return "", fmt.Errorf("kinopub: %s: %w", why, kernel.ErrReauth)
	}
	if fingerprint(k.st.Refresh) == k.st.DeadRefresh {
		k.markReauthLocked("refresh-токен уже отвергнут авторизацией")
		return "", fmt.Errorf("kinopub: %s, refresh-токен мёртв: %w", why, kernel.ErrReauth)
	}
	if k.now().Before(k.retryAt) {
		return "", fmt.Errorf("kinopub: продление отложено до %s: %w", k.retryAt.Format(time.TimeOnly), kernel.ErrUnreachable)
	}

	tok, err := k.exchange(ctx)
	var rej *rejectedError
	switch {
	case errors.As(err, &rej):
		k.st.DeadRefresh = fingerprint(k.st.Refresh)
		k.markReauthLocked("авторизация kinopub отвергла refresh-токен: " + rej.code)
		return "", fmt.Errorf("kinopub: продление (%s): %w: %w", why, kernel.ErrReauth, err)
	case err != nil:
		k.retryAt = k.now().Add(retryAfter)
		k.log.Warn("kinopub: продление токена не удалось, повторю", "why", why, "err", err)
		return "", fmt.Errorf("kinopub: продление (%s): %w: %w", why, kernel.ErrUnreachable, err)
	}
	k.st.Access = tok.access
	if tok.refresh != "" {
		// Авторизация может выдать и новый refresh: старый тогда потрачен.
		k.st.Refresh = tok.refresh
	}
	k.st.ExpiresAt = tok.expires
	k.st.RefreshedAt = k.now()
	k.clearReauthLocked()
	k.retryAt = time.Time{}
	if err := k.saveLocked(); err != nil {
		// Токен свежий и работает, но сосед и следующий запуск его не
		// увидят — и предъявят потраченный refresh. Это надо знать.
		k.log.Error("kinopub: токен продлён, но не сохранён", "file", k.file, "err", err)
	}
	k.log.Info("kinopub: токен продлён", "why", why, "expires", tok.expires)
	k.poke()
	return tok.access, nil
}

// MarkRejected — свежевыданный токен тоже отвергнут: продление не помогло.
func (k *Keeper) MarkRejected(used string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if used == k.st.Access {
		k.markReauthLocked("свежий токен тоже отвергнут")
	}
}

func (k *Keeper) markReauthLocked(reason string) {
	if !k.st.ReauthSince.IsZero() && k.st.ReauthReason == reason {
		return
	}
	if k.st.ReauthSince.IsZero() {
		k.st.ReauthSince = k.now()
	}
	k.st.ReauthReason = reason
	k.log.Error("kinopub: нужна переавторизация — выполните `make kinopub-token` и обновите KINOPUB_TOKEN/KINOPUB_REFRESH_TOKEN на сервере",
		"reason", reason)
	_ = k.saveLocked()
	k.poke()
}

func (k *Keeper) clearReauthLocked() {
	k.st.ReauthSince, k.st.ReauthReason = time.Time{}, ""
	k.poke()
}

func (k *Keeper) poke() {
	select {
	case k.kick <- struct{}{}:
	default:
	}
}

func (k *Keeper) canRefreshLocked() bool {
	return k.st.Refresh != "" && k.clientID != "" && k.clientSecret != ""
}

// ── обмен с авторизацией ────────────────────────────────────────────────

type issued struct {
	access, refresh string
	expires         time.Time
}

// rejectedError — авторизация ответила по существу «нет»: refresh-токен
// или ключи клиента больше не годятся. Повтором это не лечится.
type rejectedError struct{ code string }

func (e *rejectedError) Error() string { return "отказ авторизации: " + e.code }

func (k *Keeper) exchange(ctx context.Context) (issued, error) {
	ctx, cancel := context.WithTimeout(ctx, oauthTimeout)
	defer cancel()
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {k.clientID},
		"client_secret": {k.clientSecret},
		"refresh_token": {k.st.Refresh},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.oauthURL, strings.NewReader(form.Encode()))
	if err != nil {
		return issued{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if k.ua != "" {
		req.Header.Set("User-Agent", k.ua)
	}
	resp, err := k.hc.Do(req)
	if err != nil {
		return issued{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return issued{}, err
	}
	var r struct {
		Error        string `json:"error"`
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	_ = json.Unmarshal(body, &r)
	switch {
	case r.Error != "":
		// Сообщает о состоянии полем error, и статус при этом не 2xx.
		return issued{}, &rejectedError{code: r.Error}
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized ||
		resp.StatusCode == http.StatusForbidden:
		return issued{}, &rejectedError{code: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return issued{}, fmt.Errorf("авторизация ответила HTTP %d", resp.StatusCode)
	case r.AccessToken == "":
		return issued{}, errors.New("авторизация не выдала access-токен")
	}
	out := issued{access: r.AccessToken, refresh: r.RefreshToken}
	if r.ExpiresIn > 0 {
		out.expires = k.now().Add(time.Duration(r.ExpiresIn) * time.Second)
	}
	return out, nil
}

// ── файл ─────────────────────────────────────────────────────────────────

// lockFile — межпроцессная блокировка на время продления. Отдельный файл,
// а не сам файл пары: тот подменяется переименованием.
func (k *Keeper) lockFile() (func(), error) {
	if k.file == "" {
		return func() {}, nil
	}
	f, err := os.OpenFile(k.file+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("kpauth: блокировка: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("kpauth: блокировка: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

func (k *Keeper) readFile() (state, time.Time, error) {
	fi, err := os.Stat(k.file)
	if err != nil {
		return state{}, time.Time{}, err
	}
	b, err := os.ReadFile(k.file)
	if err != nil {
		return state{}, time.Time{}, err
	}
	var st state
	if err := json.Unmarshal(b, &st); err != nil {
		return state{}, time.Time{}, fmt.Errorf("kpauth: разбор %s: %w", k.file, err)
	}
	return st, fi.ModTime(), nil
}

// reloadLocked подхватывает пару, которую записал другой процесс.
func (k *Keeper) reloadLocked() {
	if k.file == "" {
		return
	}
	fi, err := os.Stat(k.file)
	if err != nil || fi.ModTime().Equal(k.fileMod) {
		return
	}
	st, mod, err := k.readFile()
	if err != nil || st.Access == "" {
		return
	}
	k.st, k.fileMod = st, mod
}

// saveLocked пишет пару атомарно: соседний процесс не должен прочитать
// полфайла.
func (k *Keeper) saveLocked() error {
	if k.file == "" {
		return nil
	}
	k.st.SavedAt = k.now()
	if err := writeStateFile(k.file, k.st); err != nil {
		return err
	}
	if fi, err := os.Stat(k.file); err == nil {
		k.fileMod = fi.ModTime()
	}
	return nil
}

// writeStateFile — атомарная запись файла пары: временный файл рядом, права 0600,
// переименование. Общая у хранителя и у входа по коду (device.go): оба пишут один
// и тот же формат, и хранитель подхватывает то, что записал вход.
func writeStateFile(path string, st state) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".kinopub-token-*")
	if err != nil {
		return fmt.Errorf("kpauth: запись: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("kpauth: запись: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("kpauth: запись: %w", err)
	}
	return nil
}

func fingerprint(s string) string {
	if s == "" {
		return ""
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:12])
}
