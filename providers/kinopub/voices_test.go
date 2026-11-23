package kinopub

import (
	"testing"

	kp "github.com/niazlv/kinopub-downloader/pkg/kinopub"

	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

// Подписи дорожек в общем списке озвучек обязаны сходиться с тем, как ту же
// дорожку назовёт плейлист: плеер переключает её по подписи. Образцы —
// живые ответы 03.10.2026: «Великий из бродячих псов» 3×1 и фильм 53014.
func TestVoiceTitleMatchesPlaylist(t *testing.T) {
	for _, c := range []struct {
		track    kp.AudioTrack
		playlist string
	}{
		{kp.AudioTrack{Lang: "rus", Codec: "aac", Channels: 2}, "Track 1 (RUS)"},
		{kp.AudioTrack{Lang: "jpn", Type: kp.NamedRef{Title: "Оригинал", ShortTitle: "Orig"}}, "02. Оригинал (JPN)"},
		{kp.AudioTrack{Lang: "rus", Author: &kp.NamedRef{Title: "Воротилин"},
			Type: kp.NamedRef{Title: "Одноголосый"}}, "01. Одноголосый. Воротилин (RUS)"},
	} {
		got := voiceTitle(c.track)
		if dp.VoiceKey(got) != dp.VoiceKey(c.playlist) {
			t.Errorf("%q не сходится с плейлистом %q", got, c.playlist)
		}
	}
	if got := voiceTitle(kp.AudioTrack{Lang: "jpn", Type: kp.NamedRef{ShortTitle: "Orig"}}); got != "Оригинал" {
		t.Errorf("оригинал подписан %q", got)
	}
}
