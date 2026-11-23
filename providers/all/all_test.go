package all

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/niazleushkin/kino/internal/adapter/providers/script"
	"github.com/niazleushkin/kino/internal/adapter/providers/source"
	"github.com/niazleushkin/kino/internal/bootstrap/providers"
)

// TestEveryProviderIsImported — каждый пакет площадки, регистрирующий Spec,
// подключён в all.go: иначе площадка «есть», но ни один процесс её не видит.
func TestEveryProviderIsImported(t *testing.T) {
	self, err := os.ReadFile("all.go")
	if err != nil {
		t.Fatal(err)
	}
	dirs, err := os.ReadDir("..")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		files, _ := filepath.Glob(filepath.Join("..", d.Name(), "*.go"))
		registers := false
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, _ := os.ReadFile(f)
			if strings.Contains(string(b), "source.Register(") {
				registers = true
				break
			}
		}
		imp := `"github.com/niazleushkin/kino/providers/` + d.Name() + `"`
		if registers && !strings.Contains(string(self), imp) {
			t.Errorf("площадка %s регистрирует Spec, но не подключена: добавьте в all.go\n\t_ %s", d.Name(), imp)
		}
	}
}

// TestSpecs — у каждой встроенной площадки описание полное: имя и пометка
// для экрана настроек.
func TestSpecs(t *testing.T) {
	all := source.All()
	if len(all) < 8 {
		t.Fatalf("площадок %d — подключены не все пакеты?", len(all))
	}
	for _, s := range all {
		if s.Note == "" {
			t.Errorf("%s: нет пометки для экрана настроек", s.ID)
		}
		if s.Origin != source.OriginBuiltin {
			t.Errorf("%s: origin %q", s.ID, s.Origin)
		}
	}
}

// Роли, которые ядро не выводит из имени kinopub, объявляет сама площадка
// (ADR-0018). Здесь — что они на месте.
func TestRolesMatchFormerHardcodedChoices(t *testing.T) {
	if got := source.DefaultIDs(); !slices.Equal(got, []string{"kinopub"}) {
		t.Errorf("по умолчанию: %v", got)
	}
	if got := providers.VoiceNameProviders(); !slices.Equal(got, []string{"kinopub"}) {
		t.Errorf("образец озвучек: %v", got)
	}
	if providers.HistoryProvider() != "kinopub" || providers.TitleBridgeProvider() != "kinopub" {
		t.Errorf("история %q, мост %q", providers.HistoryProvider(), providers.TitleBridgeProvider())
	}
	var withLogin []string
	for _, s := range source.All() {
		if s.Login != nil {
			withLogin = append(withLogin, s.ID)
		}
	}
	if !slices.Equal(withLogin, []string{"kinopub"}) {
		t.Errorf("вход по коду у %v", withLogin)
	}
}

// TestBundled — каждый вшитый скрипт подключён к хосту, разбирается, а файл
// назван по id.
func TestBundled(t *testing.T) {
	loaded := script.LoadFS(script.BundleFS(), source.OriginBundled)
	if len(loaded) == 0 {
		t.Fatal("вшитых площадок нет: script.Bundle не вызван?")
	}
	for _, l := range loaded {
		if l.Err != nil {
			t.Errorf("%s: %v", l.File, l.Err)
			continue
		}
		if l.File != l.Pack.Meta.ID+script.Ext {
			t.Errorf("%s: файл называется не по id (%s%s)", l.File, l.Pack.Meta.ID, script.Ext)
		}
		if l.Pack.Meta.Note == "" {
			t.Errorf("%s: нет note для экрана настроек", l.File)
		}
	}
}
