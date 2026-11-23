package animegome

import (
	"os"
	"testing"

	"github.com/niazleushkin/kino/providers/embeds"
)

// Кнопки CVH, которых у самого CVH нет, в варианты не попадают: на них
// резолв тратил все попытки и отвечал «не найдено», а Kodik и Sibnet той
// же серии оставались непроверенными.
func TestKeepPlayableCVH(t *testing.T) {
	byID := map[string]embed{
		"1:26":  {ProviderID: "26", Dubbing: "AniDUB", URL: "//animego.me/cdn-iframe/38003/3/1?dubbing=AniDUB"},
		"2:26":  {ProviderID: "26", Dubbing: "AniLibria", URL: "//animego.me/cdn-iframe/38003/3/1?dubbing=AnilibriaTV"},
		"21:26": {ProviderID: "26", Dubbing: "KANSAI", URL: "//animego.me/cdn-iframe/38003/Kansai/1/1"},
		"2:19":  {ProviderID: "19", Dubbing: "AniLibria", URL: "//kodikplayer.com/seria/1/x/720p"},
		"2:1":   {ProviderID: "1", Dubbing: "AniLibria", URL: "//video.sibnet.ru/shell.php?videoid=1"},
	}
	opts := []embeds.Option{
		{ID: "1:26", Title: "AniDUB", Player: "CVH"},
		{ID: "2:26", Title: "AniLibria", Player: "CVH"},
		{ID: "21:26", Title: "KANSAI", Player: "CVH"},
		{ID: "2:19", Title: "AniLibria", Player: "Kodik"},
		{ID: "2:1", Title: "AniLibria", Player: "Sibnet"},
	}
	ids := func(in []embeds.Option) (out []string) {
		for _, o := range in {
			out = append(out, o.ID)
		}
		return out
	}
	same := func(got, want []string) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}

	// Пустой список CVH: все кнопки CVH мертвы, остальные плееры — как были.
	if got := ids(keepPlayableCVH(opts, byID, embeds.CVHPlaylist{}, 1, false)); !same(got, []string{"2:19", "2:1"}) {
		t.Fatalf("пустой CVH: %v", got)
	}

	b, err := os.ReadFile("../embeds/testdata/cvh_playlist_serial.json")
	if err != nil {
		t.Fatal(err)
	}
	pl, err := embeds.ParseCVHPlaylist(b) // AniDUB, серии 1–11
	if err != nil {
		t.Fatal(err)
	}
	// AniDUB у CVH есть, AniLibria — нет; у кнопки без озвучки в адресе
	// хватает любого видео серии.
	if got := ids(keepPlayableCVH(opts, byID, pl, 3, false)); !same(got, []string{"1:26", "21:26", "2:19", "2:1"}) {
		t.Fatalf("серия 3: %v", got)
	}
	// Двенадцатой серии у CVH нет ни в какой озвучке.
	if got := ids(keepPlayableCVH(opts, byID, pl, 12, false)); !same(got, []string{"2:19", "2:1"}) {
		t.Fatalf("серия 12: %v", got)
	}
}
