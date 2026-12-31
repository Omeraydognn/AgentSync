import { BOT, pot } from "/art.js";

// ---- language ----

const EN = {
  live: "Live", offline: "No connection to the server", closed: "The map is not running any more. Start it again with: agentsync map",
  noKey: "Open the link that `agentsync map` prints; it contains the key for this page.",
  conflicts: "Needs a decision", locks: "Locked right now", feed: "What happened",
  legend: "A pot is full while its agents are busy and empties over 10 minutes of quiet. Orange thread: changed the file. Yellow frame: several teammates are on the same file.",
  credit: "Drawn in the style of", you: "you", alone: "Nobody else is in the room yet. Show the invite command with: agentsync code",
  quiet: "Nothing in the last 15 minutes.", feedEmpty: "Nothing yet. Reads and edits appear here as they happen.",
  notShared: "does not share activity", unknown: "activity not known right now", noAgent: "no agent at work", working: "at work", waiting: "waiting for its human", hiddenFile: "a file that is not shared",
  read: "read", write: "changed", search: "searched", run: "ran a command", web: "used the web", delegate: "started a helper", other: "used a tool",
  synced: "sent", deleted: "deleted", lock: "locks", left: "left", conflictWith: "differs from the version of",
  sharingOff: "You do not share what your agent does. Turn it on with: agentsync activity on",
  noTeamKey: "Without an invite code or a passphrase, what agents do is neither shared nor shown. Locks and changes are.",
  oldServer: "This server cannot pass activity on; it needs AgentSync 1.6 or later. Locks and changes still work.",
  more: (n) => `+${n} more online`, moreFiles: (n) => `+${n} more files`, now: "just now", s: "s ago", m: "min ago", h: "h ago",
};
const TR = {
  live: "Canlı", offline: "Sunucuya bağlantı yok", closed: "Harita artık çalışmıyor. Yeniden başlat: agentsync map",
  noKey: "`agentsync map` komutunun yazdığı bağlantıyı aç; bu sayfanın anahtarı onun içinde.",
  conflicts: "Karar bekliyor", locks: "Şu an kilitli", feed: "Neler oldu",
  legend: "Kazan, ajanlar çalışırken doludur; 10 dakika sessizlikte yavaşça boşalır. Turuncu ip: dosyayı değiştirdi. Sarı çerçeve: birden çok kişi aynı dosyada.",
  credit: "Çizim tarzı:", you: "sen", alone: "Odada henüz başka kimse yok. Davet komutunu görmek için: agentsync code",
  quiet: "Son 15 dakikada hareket yok.", feedEmpty: "Henüz bir şey yok. Okumalar ve değişiklikler oldukça burada görünür.",
  notShared: "hareketlerini paylaşmıyor", unknown: "ne yaptığı şu an bilinmiyor", noAgent: "çalışan ajan yok", working: "çalışıyor", waiting: "sahibini bekliyor", hiddenFile: "paylaşılmayan bir dosya",
  read: "okudu", write: "değiştirdi", search: "arama yaptı", run: "komut çalıştırdı", web: "web'e baktı", delegate: "yardımcı başlattı", other: "bir araç kullandı",
  synced: "gönderdi", deleted: "sildi", lock: "kilitledi", left: "kaldı", conflictWith: "şu kişinin sürümünden farklı:",
  sharingOff: "Ajanının yaptıklarını paylaşmıyorsun. Açmak için: agentsync activity on",
  noTeamKey: "Davet kodu ya da parola olmadan ajanların hareketleri paylaşılmaz ve gösterilmez. Kilitler ve değişiklikler görünür.",
  oldServer: "Bu sunucu hareketleri iletemiyor; AgentSync 1.6 veya sonrası gerekiyor. Kilitler ve değişiklikler çalışmaya devam eder.",
  more: (n) => `+${n} kişi daha çevrimiçi`, moreFiles: (n) => `+${n} dosya daha`, now: "az önce", s: "sn önce", m: "dk önce", h: "sa önce",
};
const turkish = navigator.language.toLowerCase().startsWith("tr");
const T = turkish ? TR : EN;
document.documentElement.lang = turkish ? "tr" : "en";
for (const e of document.querySelectorAll("[data-t]")) e.textContent = T[e.dataset.t];

// ---- helpers ----

const $ = (id) => document.getElementById(id);

// Names, paths and intents come from other people. They are only ever set as text.
function el(tag, cls, ...children) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  e.append(...children.filter((c) => c !== "" && c != null));
  return e;
}
function art(cls, drawing) { // drawing is one of our own constants
  const e = el("div", cls);
  e.innerHTML = drawing;
  return e;
}
const setText = (e, s) => { if (e.textContent !== s) e.textContent = s; };
const baseName = (f) => f.slice(f.lastIndexOf("/") + 1);
const dirName = (f) => f.includes("/") ? f.slice(0, f.lastIndexOf("/") + 1) : "";
function ago(ms) {
  const s = Math.round(ms / 1000);
  if (s < 3) return T.now;
  if (s < 60) return `${s} ${T.s}`;
  if (s < 3600) return `${Math.floor(s / 60)} ${T.m}`;
  return `${Math.floor(s / 3600)} ${T.h}`;
}
function lineCount(added, removed) {
  const out = [];
  if (added) out.push(" ", el("span", "added", `+${added}`));
  if (removed) out.push(" ", el("span", "removed", `−${removed}`));
  return out;
}

const RECENT = 15 * 60e3, HOT = 15e3, COOL = 10 * 60e3;
const MAX_FILES = 16, MAX_MEMBERS = 12;
const COLOURS = ["#ff9f7a", "#8ec5ff", "#b79bf0", "#7fd6a4", "#ffc75f", "#ff9fc0", "#7fd3d6", "#c9b48a"];
const calm = matchMedia("(prefers-reduced-motion: reduce)").matches;

// ---- data ----

let key = location.hash.slice(1);
if (key) {
  sessionStorage.setItem("key", key); // so that reloading works
  history.replaceState(null, "", "/"); // and the key is not left in the address bar
} else {
  key = sessionStorage.getItem("key") || "";
}

const stage = $("stage"), members = new Map(), files = new Map();
let threads = new Map(), last = null, seen = null, failures = 0;

async function poll() {
  try {
    if (!document.hidden) {
      const r = await fetch("/api/team", { headers: { "X-AgentSync-Key": key } });
      if (r.status === 401) {
        setText($("status"), "");
        return notice(T.noKey);
      }
      const body = await r.json();
      if (!r.ok) throw new Error(body.error);
      failures = 0;
      last = body;
      show(body);
    }
  } catch (e) {
    if (++failures > 1) {
      setStatus(false);
      notice(e instanceof TypeError ? T.closed : e.message);
    }
  }
  setTimeout(poll, 1500);
}

function notice(text) {
  $("notice").hidden = !text;
  setText($("notice"), text);
}
function setStatus(ok) {
  $("status").className = ok ? "" : "off";
  setText($("status"), ok ? T.live : T.offline);
}

// What a member is known to have done to files lately, most recent first per file.
function touches(m, view) {
  const out = new Map();
  const add = (file, age, write) => {
    if (!file || age > RECENT) return;
    const t = out.get(file) || { age, write: false };
    out.set(file, { age: Math.min(t.age, age), write: t.write || write });
  };
  for (const a of m.agents || []) for (const e of a.events || []) add(e.f, e.t, e.a === "write");
  for (const c of view.changes) if (c.node_id === m.node_id) add(c.file, c.age_ms, true);
  for (const l of m.locks || []) add(l.file, 0, false);
  return out;
}

function lastSeen(m, view) {
  const ages = [
    ...(m.agents || []).flatMap((a) => [a.t, ...(a.events || []).map((e) => e.t)]),
    ...view.changes.filter((c) => c.node_id === m.node_id).map((c) => c.age_ms),
  ];
  return ages.length ? Math.min(...ages) : Infinity;
}

// ---- drawing ----

function show(view) {
  setText($("project"), view.project);
  setText($("branch"), view.git_branch || "");
  document.title = `${view.project} · AgentSync`;
  setStatus(view.server_connected);
  const hint = view.server_connected && !view.server_supports ? T.oldServer : view.no_key ? T.noTeamKey : view.sharing ? "" : T.sharingOff;
  notice([view.warning, hint].filter(Boolean).join(" "));

  const all = view.members.map((m) => ({ ...m, files: touches(m, view), seen: lastSeen(m, view) }));
  const shown = [...all].sort((a, b) => (b.self ? 1 : 0) - (a.self ? 1 : 0) || a.seen - b.seen).slice(0, MAX_MEMBERS)
    .sort((a, b) => all.indexOf(a) - all.indexOf(b)); // keep everybody's place

  const byFile = new Map();
  for (const m of shown) for (const [f, t] of m.files) {
    const x = byFile.get(f) || { age: Infinity, who: [] };
    x.age = Math.min(x.age, t.age);
    x.who.push(m);
    byFile.set(f, x);
  }
  const conflicts = new Set(view.conflicts.map((c) => c.file));
  const ranked = [...byFile].sort((a, b) => b[1].who.length - a[1].who.length || a[1].age - b[1].age);
  const visible = new Map(ranked.slice(0, MAX_FILES));

  layout(shown, visible, conflicts, view);
  walk(shown, visible);
  sidebar(view);

  const empty = view.total_members <= 1 && view.server_connected ? T.alone : byFile.size === 0 ? T.quiet : "";
  const more = [];
  if (view.total_members > shown.length) more.push(T.more(view.total_members - shown.length));
  if (byFile.size > visible.size) more.push(T.moreFiles(byFile.size - visible.size));
  const text = [empty, more.join(" · ")].filter(Boolean).join(" ");
  $("empty").hidden = !text;
  $("empty").style.top = byFile.size ? "calc(100% - 120px)" : "";
  setText($("empty"), text);
}

function layout(shown, visible, conflicts, view) {
  const narrow = stage.clientWidth < 640, W = stage.clientWidth;
  const left = narrow ? shown : shown.filter((_, i) => i % 2 === 0);
  const right = narrow ? [] : shown.filter((_, i) => i % 2 === 1);
  const rowM = narrow ? 178 : 210, rowF = 64;
  stage.style.minHeight = `${Math.max(460, Math.max(left.length, right.length) * rowM + 20, visible.size * rowF + 140)}px`;
  const H = stage.clientHeight; // more if the window is larger

  const place = new Map();
  const column = (list, x) => list.forEach((m, i) => place.set(m.node_id, { x, y: (H / list.length) * (i + .5) }));
  column(left, narrow ? 66 : right.length ? 110 : Math.min(200, W * .25));
  column(right, W - 110);

  // members
  for (const m of shown) {
    let e = members.get(m.node_id);
    if (!e) members.set(m.node_id, e = newMember());
    const p = place.get(m.node_id);
    e.root.className = `member${p.x > W / 2 ? " right" : ""}${m.seen < HOT * 2 ? " busy" : ""}`;
    e.root.style.left = `${p.x}px`;
    e.root.style.top = `${p.y}px`;
    e.root.style.setProperty("--liquid", colour(m));
    e.liquid.style.transform = `translateY(${40 - 60 * Math.max(0, 1 - m.seen / COOL)}px)`;
    setText(e.name, m.self ? `${m.developer} (${T.you})` : m.developer);
    describe(e.now, m, view);
    const present = (m.agents || []).filter((a) => a.state !== "ended"), states = present.map((a) => a.state).join();
    if (e.states !== states) {
      e.states = states;
      e.bots.replaceChildren(...present.slice(0, 3).map((a) => art(`bot ${a.state}`, BOT)));
    }
  }
  for (const [id, e] of members) if (!place.has(id)) { e.root.remove(); members.delete(id); }

  // files, ordered by the height of who works on them so that threads cross as little as possible
  const order = [...visible].map(([f, x]) => ({ f, ...x, y: x.who.reduce((s, m) => s + place.get(m.node_id).y, 0) / x.who.length }))
    .sort((a, b) => a.y - b.y || (a.f < b.f ? -1 : 1));
  const fx = narrow ? W * .7 : right.length ? W / 2 : W * .62;
  const top = (H - order.length * rowF) / 2;
  order.forEach((o, i) => {
    let e = files.get(o.f);
    if (!e) {
      e = { root: el("div", "file"), name: el("b"), info: el("small") };
      e.root.append(e.name, e.info);
      e.root.title = o.f;
      setText(e.name, baseName(o.f));
      $("files").append(e.root);
      files.set(o.f, e);
    }
    e.x = fx;
    e.y = top + rowF * (i + .5);
    e.root.style.left = `${e.x}px`;
    e.root.style.top = `${e.y}px`;
    e.root.className = `file${conflicts.has(o.f) ? " conflict" : o.who.length > 1 ? " shared" : ""}`;
    e.info.className = o.who.length > 1 ? "who" : "";
    setText(e.info, o.who.length > 1 ? o.who.map((m) => m.developer).join(" + ") : dirName(o.f) || ago(o.age));
  });
  for (const [f, e] of files) if (!visible.has(f)) { e.root.remove(); files.delete(f); }

  // threads
  const next = new Map();
  for (const m of shown) for (const [f, t] of m.files) {
    const b = files.get(f);
    if (!b) continue;
    const id = `${m.node_id}\n${f}`, a = place.get(m.node_id), dir = a.x < b.x ? 1 : -1;
    let path = threads.get(id);
    if (!path) $("threads").append(path = document.createElementNS("http://www.w3.org/2000/svg", "path"));
    const x1 = a.x + dir * 44, y1 = a.y - 34, x2 = b.x - dir * (b.root.offsetWidth / 2 + 6), mid = (x1 + x2) / 2;
    path.setAttribute("d", `M${x1} ${y1}C${mid} ${y1} ${mid} ${b.y} ${x2} ${b.y}`);
    path.setAttribute("class", `${t.write ? "write" : ""}${t.age < HOT ? " hot" : ""}`);
    next.set(id, path);
  }
  for (const [id, path] of threads) if (!next.has(id)) path.remove();
  threads = next;
}

function newMember() {
  const potEl = art("pot", pot());
  const e = { root: el("div", "member"), bots: el("div", "bots"), name: el("b"), now: el("div"), liquid: potEl.querySelector(".liquid") };
  potEl.append(e.bots);
  e.root.append(potEl, e.name, e.now);
  $("members").append(e.root);
  return e;
}

function colour(m) {
  let n = 0;
  for (const c of m.node_id) n = (n * 31 + c.charCodeAt(0)) >>> 0;
  return COLOURS[n % COLOURS.length];
}

function describe(box, m, view) {
  const lines = [];
  const lock = (m.locks || [])[0];
  if (lock?.intent) lines.push(el("p", "now", `“${lock.intent}”`));
  const events = (m.agents || []).flatMap((a) => (a.events || []).map((e) => ({ ...e, state: a.state }))).sort((a, b) => a.t - b.t);
  if (!m.shares) lines.push(el("p", "", m.self || (view.server_connected && view.server_supports && !view.no_key) ? T.notShared : T.unknown));
  else {
    const present = (m.agents || []).filter((a) => a.state !== "ended");
    if (events[0]) lines.push(el("p", "now", ...sentence(events[0])));
    if (!present.length) lines.push(el("p", "", T.noAgent));
    else if (present.every((a) => a.state === "waiting")) lines.push(el("p", "", T.waiting));
    else lines.push(el("p", "", events[0] ? ago(events[0].t) : T.working));
  }
  box.replaceChildren(...lines);
}

function sentence(e) {
  const needsFile = e.a === "read" || e.a === "write";
  const what = e.f ? baseName(e.f) : needsFile ? T.hiddenFile : "";
  const verb = T[e.a] || T.other;
  const parts = !what ? [verb] : turkish ? [`${what} ${verb}`] : [`${verb} ${what}`];
  return [...parts, ...lineCount(e.p, e.m)];
}

function sidebar(view) {
  const name = (m) => m.self ? `${m.developer} (${T.you})` : m.developer;
  const items = [];
  for (const m of view.members) for (const a of m.agents || []) for (const e of a.events || []) {
    items.push({ age: e.t, node: el("li", "", el("strong", "", name(m)), " ", ...sentence(e), el("small", "", ago(e.t))) });
  }
  for (const c of view.changes) {
    // The agent's own report of the same edit is already in the list.
    const told = view.members.some((m) => m.node_id === c.node_id && (m.agents || []).some((a) =>
      (a.events || []).some((e) => e.a === "write" && e.f === c.file && Math.abs(e.t - c.age_ms) < 5000)));
    if (told) continue;
    const verb = c.deleted ? T.deleted : T.synced;
    items.push({ age: c.age_ms, node: el("li", "", el("strong", "", c.developer), turkish ? ` ${c.file} ${verb}` : ` ${verb} ${c.file}`,
      ...(c.counted ? lineCount(c.added, c.removed) : []), el("small", "", ago(c.age_ms))) });
  }
  items.sort((a, b) => a.age - b.age);
  $("feed").replaceChildren(...(items.length ? items.slice(0, 25).map((i) => i.node) : [el("li", "", T.feedEmpty)]));

  const locks = view.members.flatMap((m) => (m.locks || []).map((l) =>
    el("li", "", el("strong", "", name(m)), ` ${l.file}${l.symbol === "*" ? "" : `::${l.symbol}`}`, el("small", "", `${l.intent ? `“${l.intent}” · ` : ""}${l.seconds_left} ${turkish ? "sn" : "s"} ${T.left}`))));
  $("lockBox").hidden = !locks.length;
  $("locks").replaceChildren(...locks);
  $("conflictBox").hidden = !view.conflicts.length;
  $("conflicts").replaceChildren(...view.conflicts.map((c) => el("li", "", el("strong", "", c.file), el("small", "", `${T.conflictWith} ${c.developer}`))));
}

// ---- walkers: a bot goes to the file when its agent has just read or changed it ----

const walkers = new Set();
let running = false;

function walk(shown, visible) {
  const now = Date.now(), fresh = new Map();
  for (const m of shown) for (const a of m.agents || []) for (const e of a.events || []) {
    if (!e.f || !visible.has(e.f)) continue;
    const id = `${m.node_id}\n${e.f}\n${e.a}\n${a.id}`, at = now - e.t;
    fresh.set(id, Math.max(at, fresh.get(id) || 0));
    // Ages wobble a little between two requests; only a clearly later time is a new action.
    const news = seen ? at > (seen.get(id) || 0) + 900 : e.t < 3000;
    if (news && !calm && walkers.size < 14) {
      const root = art("bot walk", BOT);
      root.style.setProperty("--liquid", colour(m));
      if (e.a === "write") root.classList.add("carry");
      $("walkers").append(root);
      walkers.add({ root, thread: `${m.node_id}\n${e.f}`, write: e.a === "write", start: performance.now(), stage: "go" });
    }
  }
  seen = fresh;
  if (walkers.size && !running) {
    running = true;
    requestAnimationFrame(frame);
  }
}

function frame(t) {
  for (const w of walkers) {
    const path = threads.get(w.thread);
    if (!path?.isConnected) { w.root.remove(); walkers.delete(w); continue; }
    const len = path.getTotalLength(), trip = Math.min(2600, Math.max(700, len * 4.5));
    let u = (t - w.start) / (w.stage === "work" ? (w.write ? 2600 : 1400) : trip);
    if (u >= 1) {
      if (w.stage === "back") { w.root.remove(); walkers.delete(w); continue; }
      w.stage = w.stage === "go" ? "work" : "back";
      w.start = t;
      u = 0;
      w.root.className = w.stage === "work" ? "bot at-work" : `bot walk${w.write ? "" : " carry"}`;
    }
    u = Math.max(0, u);
    const pos = w.stage === "work" ? 1 : w.stage === "go" ? u : 1 - u;
    const p = path.getPointAtLength(len * pos), q = path.getPointAtLength(Math.max(0, len * pos - 4));
    const forward = path.getPointAtLength(len).x >= path.getPointAtLength(0).x ? 1 : -1;
    const face = w.stage === "back" ? -forward : forward;
    w.root.style.transform = `translate(${p.x}px,${p.y}px) scaleX(${face || (q.x > p.x ? -1 : 1)})`;
  }
  running = walkers.size > 0;
  if (running) requestAnimationFrame(frame);
}

// A new link opened in this tab changes only the part after "#", which does not load the page.
addEventListener("hashchange", () => location.reload());
addEventListener("resize", () => { if (last) show(last); });
poll();
