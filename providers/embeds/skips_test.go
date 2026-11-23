package embeds

import (
	"reflect"
	"testing"

	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

func TestParseSpans(t *testing.T) {
	cases := []struct {
		in   string
		want []Span
	}{
		// Kodik, страница первой серии.
		{"00:00-01:51,22:53-24:37", []Span{{StartMS: 0, EndMS: 111_000}, {StartMS: 1_373_000, EndMS: 1_477_000}}},
		// Kodik, следующие серии: начало голым нулём.
		{"0-1:50,22:55-24:05", []Span{{StartMS: 0, EndMS: 110_000}, {StartMS: 1_375_000, EndMS: 1_445_000}}},
		// Alloha: секунды.
		{"0-11,2921-3096", []Span{{StartMS: 0, EndMS: 11_000}, {StartMS: 2_921_000, EndMS: 3_096_000}}},
		{"01:02:03-01:03:00", []Span{{StartMS: 3_723_000, EndMS: 3_780_000}}},
		{"12.5-20", []Span{{StartMS: 12_500, EndMS: 20_000}}},
		// Мусор пропускается, остальное разбирается.
		{"abc,10-5,7-,1:00-1:30", []Span{{StartMS: 60_000, EndMS: 90_000}}},
		{"", nil},
	}
	for _, c := range cases {
		if got := ParseSpans(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ParseSpans(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestSegments_DropsAbsurd(t *testing.T) {
	got := Segments([]Span{{StartMS: 0, EndMS: 90_000}, {StartMS: 100_000, EndMS: 100_000 + 11*60*1000}})
	want := []dp.Segment{{Kind: dp.SegSkip, StartMS: 0, EndMS: 90_000}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// Разметка Kodik лежит на странице и описывает её собственное видео.
func TestParseKodikPage_Skips(t *testing.T) {
	p, err := ParseKodikPage(string(fixture(t, "kodik_serial_skip.html")))
	if err != nil {
		t.Fatal(err)
	}
	want := []Span{{StartMS: 0, EndMS: 111_000}, {StartMS: 1_373_000, EndMS: 1_477_000}}
	if !reflect.DeepEqual(p.Skips, want) {
		t.Fatalf("skips = %v, want %v", p.Skips, want)
	}
	if p.VID != "1076776" || p.VHash != "a4aee6ff9caee602d43a4dc04a2b6689" {
		t.Fatalf("vInfo = %s/%s", p.VID, p.VHash)
	}
}

func TestParseKodikPage_NoSkips(t *testing.T) {
	p, err := ParseKodikPage(string(fixture(t, "kodik_serial.html")))
	if err != nil {
		t.Fatal(err)
	}
	if p.Skips != nil {
		t.Fatalf("skips = %v, want none", p.Skips)
	}
}

func TestParseAllohaMedia_SkipTime(t *testing.T) {
	m, err := ParseAllohaMedia(fixture(t, "alloha_bnsi_serial.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Span{{StartMS: 0, EndMS: 11_000}, {StartMS: 2_921_000, EndMS: 3_096_000}}
	if !reflect.DeepEqual(m.Skips, want) {
		t.Fatalf("skips = %v, want %v", m.Skips, want)
	}
	st, err := m.Stream(0, 1080, false, "https://play.example", m.Until)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st.Skips, want) {
		t.Fatalf("stream skips = %v, want %v", st.Skips, want)
	}

	// skipTime: null — разметки нет.
	m, err = ParseAllohaMedia(fixture(t, "alloha_bnsi_serial_subs.json"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Skips != nil {
		t.Fatalf("skips = %v, want none", m.Skips)
	}
}
