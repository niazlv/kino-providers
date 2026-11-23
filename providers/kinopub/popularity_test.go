package kinopub

import (
	"testing"

	kp "github.com/niazlv/kinopub-downloader/pkg/kinopub"
)

// Образцы — живые ответы 08.10.2026: длинный сериал не должен заслонять фильм
// одними посерийными просмотрами, а свежий сериал, которого Кинопоиск ещё
// почти не знает, — пропадать из-за малого числа оценок.
func TestPopularityOf(t *testing.T) {
	for _, c := range []struct {
		name string
		it   kp.Item
		want int64
	}{
		{"фильм: оценок больше просмотров", kp.Item{Views: 727866, KinopoiskVotes: 848005,
			Duration: kp.Duration{Average: 9330, Total: 9330}}, 848005},
		{"длинный сериал: просмотры делятся на 280 серий", kp.Item{Views: 20498573, KinopoiskVotes: 517578,
			Duration: kp.Duration{Average: 1200, Total: 336000}}, 517578},
		{"свежий сериал: просмотров на серию больше оценок", kp.Item{Views: 722982, KinopoiskVotes: 6655,
			Duration: kp.Duration{Average: 3000, Total: 24000}}, 90372},
		{"Кинопоиск не знает — IMDb", kp.Item{Views: 36863, IMDBVotes: 3739,
			Duration: kp.Duration{Average: 1420, Total: 35500}}, 3739},
		{"без длительности просмотры как есть", kp.Item{Views: 500}, 500},
		{"ничего не известно", kp.Item{}, 0},
	} {
		if got := popularityOf(c.it); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}
