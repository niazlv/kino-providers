// AnimeVost — аниме в озвучке AnimeVost. Открытый API приложения
// (api.animetop.info) и свои MP4 на video.animetop.info: без плееров-
// посредников, без ключей и без VPN. Сверено 2026-11-23.
//
//   POST /v1/search  name=…   — поиск, полные карточки
//   POST /v1/info    id=…     — карточка релиза
//   POST /v1/playlist id=…    — серии: [{name: "1 серия", hd, std, preview}]
//   GET  /v1/last?page=&quantity= — свежие релизы, по 40 (обход для сервера)
//
// Релиз — один сезон («Чёрный клевер (второй сезон)»), как у остальных
// аниме-площадок; номеров MAL у площадки нет, склейка — по названиям и году.

var API = "https://api.animetop.info/v1";

source({
  id: "animevost",
  name: "AnimeVost",
  version: "1.0.4",
  kind: "anime",
  note: "Аниме в озвучке AnimeVost: свои MP4 до 720p, без ключей и VPN.",
  hosts: ["animetop.info"], // api. — каталог, video. — файлы (проверка 720p)
  home: API + "/last?page=1&quantity=1",

  search: function (query, limit) {
    var r = http.json(API + "/search", { form: { name: query } });
    return (r.data || []).slice(0, limit).map(remember).map(toTitle);
  },

  title: function (id) {
    var it = cache.get("info:" + id);
    if (!it) {
      var r = http.json(API + "/info", { form: { id: id } });
      if (!r.data || !r.data.length) throw NotFound("релиза " + id + " нет");
      it = remember(r.data[0]);
    }
    return toTitle(it);
  },

  episodes: function (id) {
    var t = this.title(id);
    var list = playlist(id);
    if (t.movie) {
      return list.length ? [{ season: 0, episode: 1, thumb: list[0].preview }] : [];
    }
    var out = [];
    list.forEach(function (e) {
      var n = episodeNo(e.name);
      if (n > 0) out.push({ season: 1, episode: n, title: e.name, thumb: e.preview });
    });
    return out;
  },

  voices: function (req) {
    return [{ id: "animevost", title: "AnimeVost" }];
  },

  resolve: function (req) {
    var list = playlist(req.id);
    var e = null;
    for (var i = 0; i < list.length; i++) {
      var n = episodeNo(list[i].name);
      if (req.season === 0 ? i === 0 : n === req.episode) { e = list[i]; break; }
    }
    if (!e) throw NotFound("серии " + req.episode + " нет");
    // У старых релизов ссылка на 720p объявлена, а файла нет (404): её
    // проверяем одним байтом и, если нет, отдаём обычное качество.
    var hd = e.hd && !(req.maxHeight > 0 && req.maxHeight < 720) && exists(https(e.hd));
    var file = https(hd ? e.hd : e.std);
    return {
      protocol: "PROGRESSIVE",
      url: file,
      // Обычное качество у старых релизов — 480×272, у новых — другое: высоту
      // не называем, чтобы не врать в подписи качества.
      heights: hd ? [720] : [],
      variants: [{ id: "animevost", title: "AnimeVost" }],
      variant: "animevost",
      audios: [{ id: "0", language: "rus", title: "AnimeVost" }],
      ttl: 12 * 3600,
    };
  },

  // Обход для сервера: свежие релизы (since задан) или весь каталог. API
  // отдаёт не больше 40 на страницу (quantity больше — всё равно 40), всего
  // ~3600 релизов — ~91 страница; конец — пустая страница или count.
  changed: function (since, emit) {
    var per = 40;
    var pages = since ? 2 : 200;
    for (var page = 1; page <= pages; page++) {
      var r = http.json(API + "/last", { query: { page: page, quantity: per } });
      var items = r.data || [];
      // Карточка из списка полная: серии (episodes) возьмут её отсюда, без
      // второго запроса на каждый тайтл.
      items.forEach(function (it) { emit(toTitle(remember(it))); });
      var total = (r.state && r.state.count) || 0;
      if (!items.length || (total && page * per >= total)) break;
    }
  },
});

function exists(file) {
  var key = "exists:" + file;
  var got = cache.get(key);
  if (got !== undefined) return got;
  var ok = http.get(file, { headers: { Range: "bytes=0-0" } }).status < 400;
  cache.put(key, ok, 6 * 3600);
  return ok;
}

// remember — карточка релиза на час: поиск и обход уже принесли её целиком.
function remember(it) {
  if (it && it.id) cache.put("info:" + it.id, it, 3600);
  return it;
}

function playlist(id) {
  var key = "playlist:" + id;
  var got = cache.get(key);
  if (got) return got;
  var r = http.post(API + "/playlist", { form: { id: id } });
  if (r.status === 404) throw NotFound("серий нет");
  if (!r.ok) throw Unavailable("playlist: HTTP " + r.status);
  var list = r.json();
  if (!Array.isArray(list)) list = [];
  // Площадка отдаёт серии не по порядку.
  list.sort(function (a, b) { return episodeNo(a.name) - episodeNo(b.name); });
  cache.put(key, list, 600);
  return list;
}

// «Провожающая … Фрирен / Sousou no Frieren [1-28 из 28]»
function toTitle(it) {
  var full = String(it.title || "");
  var marks = full.match(/\[([^\]]*)\]/);
  var name = full.replace(/\s*\[[^\]]*\]\s*/g, " ").trim();
  var parts = name.split(" / ");
  var ru = parts[0].trim();
  var orig = parts.length > 1 ? parts.slice(1).join(" / ").trim() : "";
  var type = String(it.type || "");
  var movie = /фильм/i.test(type);
  var aired = 0, total = 0;
  if (marks) {
    var m = marks[1].match(/(\d+)\s*-\s*(\d+)(?:\s*из\s*(\d+))?/);
    if (m) { aired = +m[2]; total = m[3] ? +m[3] : 0; }
  }
  return {
    id: it.id,
    title: stripSeason(ru),
    original: stripSeason(orig),
    season: seasonOf(ru),
    movie: movie,
    year: +it.year || 0,
    plot: html.text(it.description || ""),
    genres: String(it.genre || "").split(",").map(function (g) { return g.trim(); })
      .filter(function (g) { return g; })
      .map(function (g) { return g.charAt(0).toUpperCase() + g.slice(1); }),
    poster: https(it.urlImagePreview || ""),
    aired: aired,
    finished: total > 0 && aired >= total,
    popularity: +it.votes || 0,
  };
}

var ORD = { "перв": 1, "втор": 2, "трет": 3, "четв": 4, "пят": 5, "шест": 6, "седьм": 7, "восьм": 8, "девят": 9, "десят": 10 };

function seasonOf(ru) {
  var m = ru.match(/\(([а-яё]+)[а-яё]*\s+сезон\)/i) || ru.match(/\((\d+)\s*сезон\)/i);
  if (!m) return 1;
  if (/^\d+$/.test(m[1])) return +m[1];
  var w = m[1].toLowerCase();
  for (var k in ORD) if (w.indexOf(k) === 0) return ORD[k];
  return 1;
}

function stripSeason(s) {
  return s.replace(/\s*\([^)]*сезон[^)]*\)\s*/i, " ").trim();
}

function episodeNo(name) {
  var m = String(name || "").match(/(\d+)/);
  return m ? +m[1] : 0;
}

function https(u) {
  return String(u || "").replace(/^http:\/\//, "https://");
}
