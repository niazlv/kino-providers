// Package embeds — чужие плееры, через которые аниме-площадки отдают видео:
// Kodik, CDNVideoHub, AniBoom, Sibnet.
//
// Площадка вроде AnimeGO сама видео не хранит: на странице серии стоит
// iframe одного из этих плееров, и уже он знает, где лежат байты. Платформе
// плеер не нужен (у неё свой), нужен адрес потока, и этот пакет проходит
// цепочку плеера до него. Общий для всех аниме-площадок: одни и те же
// плееры встраивают разные сайты, и разбор каждого должен жить в одном
// месте — иначе поломку при смене плеера пришлось бы чинить дважды.
//
// Пакет ничего не знает о платформе: ни тайтлов, ни тикетов. На выходе —
// Stream, описание переноса. Клиент, Stream и разбор HTML — общие для любой
// площадки и живут в ядре (sitekit, ADR-0018); здесь — их прежние имена.
package embeds

import "github.com/niazleushkin/kino/internal/adapter/providers/sitekit"

// UserAgent — один на весь путь: CDNVideoHub привязывает ссылку к семейству
// браузера, выдавшего её (srcAg=CHROME_MAC), и другой UA получает 400.
const UserAgent = sitekit.UserAgent

type (
	Stream   = sitekit.Stream
	Client   = sitekit.Client
	Response = sitekit.Response
	Span     = sitekit.Span
)

var (
	NewClient = sitekit.NewClient
	Attrs     = sitekit.Attrs
	Text      = sitekit.Text
	OriginOf  = sitekit.OriginOf
	statusErr = sitekit.StatusErr
	absURL    = sitekit.AbsURL
)
