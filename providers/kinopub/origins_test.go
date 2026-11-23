package kinopub

import (
	"testing"

	"github.com/niazleushkin/kino/internal/domain/playback"
)

// Хосты, которые площадка отдаёт в мастер-плейлисте и сегментах, должны
// проходить проверку шлюза, а похожие чужие — нет.
func TestAllowedOrigins(t *testing.T) {
	up := playback.Upstream{AllowedOrigins: allowedOrigins}
	for _, h := range []string{
		"api.service-kp.com",
		"api.srvkp.com", // с 13.11.2026 мастер-плейлисты здесь
		"0f3a.ams-static-07.cdntogo.net",
	} {
		if !up.OriginAllowed(h) {
			t.Errorf("%s должен быть разрешён", h)
		}
	}
	for _, h := range []string{"evil-srvkp.com", "srvkp.com.evil.net", "example.com"} {
		if up.OriginAllowed(h) {
			t.Errorf("%s не должен быть разрешён", h)
		}
	}
}
