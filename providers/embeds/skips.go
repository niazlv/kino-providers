package embeds

import (
	"strconv"
	"strings"

	dp "github.com/niazleushkin/kino/internal/domain/provider"
)

// ParseSpans разбирает интервалы пропуска так, как их пишут плееры:
// через запятую, «от-до», время секундами или «мм:сс», «чч:мм:сс».
//
// Сверено 03.10.2026: Kodik — "00:00-01:51,22:53-24:37" и "0-1:50,22:55-24:05"
// (вызов parseSkipButton на странице серии), Alloha — "0-11,2921-3096"
// (поле skipTime ответа /bnsi). Непонятный кусок пропускается молча:
// без кнопки серия смотрится, с кривой — съедается.
func ParseSpans(s string) []Span {
	var out []Span
	for _, part := range strings.Split(s, ",") {
		a, b, ok := strings.Cut(strings.TrimSpace(part), "-")
		if !ok {
			continue
		}
		from, ok1 := clockMS(a)
		to, ok2 := clockMS(b)
		if !ok1 || !ok2 || to <= from {
			continue
		}
		out = append(out, Span{StartMS: from, EndMS: to})
	}
	return out
}

// clockMS — «83», «1:23», «01:01:23», «83.5» в миллисекунды.
func clockMS(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	var total float64
	for _, f := range strings.Split(s, ":") {
		v, err := strconv.ParseFloat(strings.TrimSpace(f), 64)
		if err != nil || v < 0 {
			return 0, false
		}
		total = total*60 + v
	}
	return int64(total * 1000), true
}

// Segments — интервалы плеера как разметка потока. Вид неизвестен
// (SegSkip): опенинг это или титры, решит плеер по месту в серии.
func Segments(spans []Span) []dp.Segment {
	var out []dp.Segment
	for _, sp := range spans {
		seg := dp.Segment{Kind: dp.SegSkip, StartMS: sp.StartMS, EndMS: sp.EndMS}
		if seg.Valid() {
			out = append(out, seg)
		}
	}
	return out
}
