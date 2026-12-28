"use strict";

const REFRESH_MS = 5000;
const SPAN = { "1h": 3600, "6h": 21600, "24h": 86400 };
const BAND = { ok: "#0b6250", warn: "#f7b92b", critical: "#b92a2c", pending: "#4b5d63" };
const LEVEL_TEXT = { ok: "Çalışıyor", warn: "Son kontrol başarısız", critical: "Çalışmıyor", pending: "Kontrol ediliyor" };
const EVENT_TEXT = { ok: "Düzeldi", warn: "Uyarı", critical: "Sorun", info: "Bilgi" };
const ICON = {
  ok: "M4.5 8.2l2.4 2.4 4.6-5",
  warn: "M8 4.2v4.6M8 11.4v.1",
  critical: "M5.3 5.3l5.4 5.4M10.7 5.3l-5.4 5.4",
  pending: "M5 8h6",
  info: "M8 7.4v4M8 4.6v.1",
};

const $ = (id) => document.getElementById(id);
const nf = (digits) => new Intl.NumberFormat("tr-TR", { maximumFractionDigits: digits });
const n0 = nf(0), n1 = nf(1), n2 = nf(2);
const pct = (v, f = n0) => "%" + f.format(v);
const clock = new Intl.DateTimeFormat("tr-TR", { hour: "2-digit", minute: "2-digit" });
const dayClock = new Intl.DateTimeFormat("tr-TR", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
const time = (sec) => clock.format(sec * 1000);

function bytes(b) {
  const units = ["B", "KB", "MB", "GB", "TB", "PB"];
  let i = 0;
  while (b >= 1024 && i < units.length - 1) { b /= 1024; i++; }
  return (b < 10 ? n1 : n0).format(b) + " " + units[i];
}
function duration(sec) {
  if (sec < 60) return `${sec} sn`;
  if (sec < 3600) return `${Math.round(sec / 60)} dk`;
  const d = Math.floor(sec / 86400), h = Math.floor(sec % 86400 / 3600), m = Math.floor(sec % 3600 / 60);
  return d ? `${d} gün` + (h ? ` ${h} sa` : "") : `${h} sa` + (m ? ` ${m} dk` : "");
}
function el(tag, props = {}, ...kids) {
  const e = Object.assign(document.createElement(tag), props);
  e.append(...kids);
  return e;
}
function svg(tag, attrs = {}, ...kids) {
  const e = document.createElementNS("http://www.w3.org/2000/svg", tag);
  set(e, attrs);
  e.append(...kids);
  return e;
}
function set(e, attrs) { for (const k in attrs) e.setAttribute(k, attrs[k]); }

function setIcon(icon, level, label) {
  set(icon, { class: "lv-" + level, "aria-label": label });
  icon.replaceChildren(
    svg("circle", { cx: 8, cy: 8, r: 8, fill: "currentColor" }),
    svg("path", { d: ICON[level], fill: "none", stroke: "var(--sheet)", "stroke-width": 1.8, "stroke-linecap": "round", "stroke-linejoin": "round" }));
}

/* İpucu: işaretçi veya klavye odağı aynı içeriği gösterir. */
const tip = $("tip");
function showTip(x, y, value, ...lines) {
  tip.replaceChildren(el("b", { textContent: value }), ...lines.map((t) => el("div", { textContent: t })));
  tip.hidden = false;
  const w = tip.offsetWidth, h = tip.offsetHeight;
  const left = Math.max(8, Math.min(innerWidth - w - 8, x - w / 2));
  const top = y - h - 10 < 8 ? y + 50 : y - h - 10;
  tip.style.transform = `translate(${Math.round(left)}px, ${Math.round(top)}px)`;
}

/* Yatay eksende gezinen her grafik için ortak etkileşim. show(null) temizler. */
function scrub(target, count, indexAt, show) {
  let i = null;
  const go = (n) => { i = n; show(n); if (n === null) tip.hidden = true; };
  target.addEventListener("pointermove", (e) => go(indexAt(e.clientX)));
  target.addEventListener("pointerdown", (e) => go(indexAt(e.clientX)));
  target.addEventListener("pointerleave", () => go(null));
  target.addEventListener("focus", () => { if (target.matches(":focus-visible")) go(count - 1); });
  target.addEventListener("blur", () => go(null));
  target.addEventListener("keydown", (e) => {
    const next = { ArrowLeft: (i ?? count) - 1, ArrowRight: (i ?? -1) + 1, Home: 0, End: count - 1 }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    go(Math.max(0, Math.min(count - 1, next)));
  });
  return () => { if (i !== null) show(i); };
}

class LineChart {
  constructor(box, name) {
    this.box = box; this.name = name; this.values = [];
    this.root = svg("svg", { tabindex: 0, role: "group" });
    this.gridG = svg("g"); this.marks = svg("g"); this.hover = svg("g");
    this.root.append(this.gridG, this.marks, this.hover);
    box.append(this.root);
    this.refreshHover = null;
    new ResizeObserver(() => this.draw()).observe(box);
  }
  update(values, start, end) {
    Object.assign(this, { values, start, end });
    this.refreshHover ??= scrub(this.root, values.length, (x) => this.indexAt(x), (i) => this.show(i));
    this.draw();
    this.refreshHover();
  }
  get size() { return { w: this.box.clientWidth, h: this.box.clientHeight }; }
  x(i) { return 36 + (i + .5) / this.values.length * (this.size.w - 42); }
  y(v) { return 8 + (1 - v / 100) * (this.size.h - 32); }
  indexAt(clientX) {
    const f = (clientX - this.root.getBoundingClientRect().left - 36) / (this.size.w - 42);
    return Math.max(0, Math.min(this.values.length - 1, Math.floor(f * this.values.length)));
  }
  draw() {
    const { w, h } = this.size;
    if (!this.values.length || !w) return;
    this.root.setAttribute("viewBox", `0 0 ${w} ${h}`);
    const grid = [];
    for (const v of [0, 50, 100]) {
      const y = Math.round(this.y(v));
      grid.push(svg("line", { class: "grid", x1: 36, x2: w - 6, y1: y, y2: y }));
      const t = svg("text", { x: 28, y: y + 4, "text-anchor": "end" });
      t.textContent = pct(v);
      grid.push(t);
    }
    [["start", 36, this.start], ["middle", 36 + (w - 42) / 2, (this.start + this.end) / 2], ["end", w - 6, this.end]].forEach(([anchor, x, at]) => {
      const t = svg("text", { x, y: h - 4, "text-anchor": anchor });
      t.textContent = anchor === "end" ? "şimdi" : time(at);
      grid.push(t);
    });
    this.gridG.replaceChildren(...grid);

    // Veri olmayan kovalarda çizgi kesilir.
    const runs = [];
    this.values.forEach((v, i) => {
      if (v === null) return;
      if (i === 0 || this.values[i - 1] === null) runs.push([]);
      runs.at(-1).push([this.x(i), this.y(v)]);
    });
    const marks = [];
    for (const r of runs) {
      const d = "M" + r.map((p) => p.map((n) => n.toFixed(1)).join(" ")).join("L");
      const base = this.y(0);
      marks.push(svg("path", { class: "area", d: `${d}L${r.at(-1)[0]} ${base}L${r[0][0]} ${base}Z` }), svg("path", { class: "line", d }));
    }
    if (runs.length) {
      const [cx, cy] = runs.at(-1).at(-1);
      marks.push(svg("circle", { class: "dot", cx, cy, r: 4.5 }));
    }
    this.marks.replaceChildren(...marks);
    const known = this.values.filter((v) => v !== null);
    this.root.setAttribute("aria-label", known.length
      ? `${this.name} geçmişi, en düşük ${pct(Math.min(...known))}, en yüksek ${pct(Math.max(...known))}. Ok tuşlarıyla gezinin.`
      : `${this.name} geçmişi, henüz veri yok.`);
  }
  show(i) {
    this.hover.replaceChildren();
    if (i === null) return;
    const v = this.values[i], x = this.x(i), step = (this.end - this.start) / this.values.length;
    const kids = [svg("line", { class: "cross", x1: x, x2: x, y1: this.y(100), y2: this.y(0) })];
    if (v !== null) kids.push(svg("circle", { class: "dot", cx: x, cy: this.y(v), r: 4.5 }));
    this.hover.append(...kids);
    const r = this.root.getBoundingClientRect();
    showTip(r.left + x, r.top + this.y(v ?? 100), v === null ? "Veri yok" : pct(v, n1), time(this.start + i * step));
  }
}

class SiteRow {
  constructor(count) {
    this.icon = svg("svg", { width: 20, height: 20, viewBox: "0 0 16 16", role: "img" });
    this.name = el("span");
    this.link = el("a", { target: "_blank", rel: "noreferrer" });
    this.reason = el("p", { className: "reason" });
    this.bars = Array.from({ length: count }, () => svg("rect"));
    this.strip = svg("svg", { tabindex: 0, role: "group", preserveAspectRatio: "none" }, ...this.bars);
    this.from = el("span"); this.peak = el("span");
    this.facts = {};
    const facts = el("dl", { className: "facts" });
    for (const [k, label] of [["code", "HTTP"], ["ms", "Yanıt"], ["uptime", "Erişim"], ["cert", "SSL"]]) {
      this.facts[k] = el("dd");
      facts.append(el("div", {}, el("dt", { textContent: label }), this.facts[k]));
    }
    this.node = el("li", {},
      el("div", { className: "site" }, el("p", { className: "site-name" }, this.icon, this.name), this.link, this.reason),
      el("div", { className: "strip" }, this.strip, el("div", { className: "strip-foot" }, this.from, this.peak, el("span", { textContent: "şimdi" }))),
      facts);
    new ResizeObserver(() => this.draw()).observe(this.strip);
    this.refreshHover = scrub(this.strip, count, (x) => {
      const r = this.strip.getBoundingClientRect();
      return Math.max(0, Math.min(count - 1, Math.floor((x - r.left) / r.width * count)));
    }, (i) => this.show(i));
  }
  update(s, start, end) {
    Object.assign(this, { s, start, end });
    setIcon(this.icon, s.level, LEVEL_TEXT[s.level]);
    this.name.textContent = s.name;
    this.link.href = s.url;
    this.link.textContent = s.url.replace(/^https?:\/\//, "").replace(/\/$/, "");
    this.reason.textContent = s.reason;
    this.reason.hidden = !s.reason;
    this.facts.code.textContent = s.code || "–";
    this.facts.ms.textContent = s.checked && !s.reason ? `${n0.format(s.ms)} ms` : "–";
    this.facts.uptime.textContent = s.uptime === null ? "–" : pct(s.uptime, n2);
    this.facts.cert.textContent = s.certDays === null ? "–" : s.certDays < 0 ? "Doldu" : `${n0.format(s.certDays)} gün`;
    this.facts.cert.className = s.certDays === null || s.certDays >= 14 ? "" : s.certDays < 3 ? "lv-critical" : "lv-warn";
    this.from.textContent = time(start);
    this.max = Math.max(0, ...s.buckets.map((b) => b.ms ?? 0));
    this.peak.textContent = this.max ? `en yavaş ${n0.format(this.max)} ms` : "";
    this.strip.setAttribute("aria-label", `${s.name} yanıt süresi geçmişi. Ok tuşlarıyla gezinin.`);
    this.draw();
    this.refreshHover();
  }
  draw() {
    const w = this.strip.clientWidth, h = 40;
    if (!this.s || !w) return;
    this.strip.setAttribute("viewBox", `0 0 ${w} ${h}`);
    const slot = w / this.bars.length;
    this.bars.forEach((rect, i) => {
      const b = this.s.buckets[i];
      // Kesinti olan dilim tam boy kırmızıdır; tek hatalı kontrol bile gözden kaçmaz.
      const kind = b.fail ? "b-fail" : b.ok ? "b-ok" : "b-none";
      const height = b.fail ? h : b.ok ? Math.max(3, b.ms / (this.max || 1) * h) : 2;
      set(rect, { class: kind, x: i * slot, y: h - height, width: Math.max(1, slot - 2), height, rx: Math.min(1.5, height / 2) });
    });
  }
  show(i) {
    this.strip.classList.toggle("dimmed", i !== null);
    this.bars.forEach((r, j) => r.classList.toggle("on", j === i));
    if (i === null) return;
    const b = this.s.buckets[i], r = this.strip.getBoundingClientRect(), n = this.bars.length;
    const at = this.start + i * (this.end - this.start) / n;
    const value = b.ms !== null ? `${n0.format(b.ms)} ms` : b.fail ? "Başarısız" : "Veri yok";
    const lines = [time(at)];
    if (b.fail) lines.push(`${b.ok + b.fail} kontrolün ${b.fail} tanesi başarısız`);
    showTip(r.left + (i + .5) * r.width / n, r.top, value, ...lines);
  }
}

const charts = { cpu: new LineChart($("cpu-chart"), "İşlemci"), mem: new LineChart($("mem-chart"), "Bellek") };
let rows = [];
let last = null;
let range = "1h";
try { const saved = localStorage.getItem("monitor-range"); if (saved in SPAN) range = saved; } catch { /* depolama kapalı olabilir */ }

function setBand(level, headline, issues) {
  document.body.dataset.level = level;
  // aria-live bölgesi yalnızca içerik gerçekten değişince okunsun.
  if ($("headline").textContent !== headline) $("headline").textContent = headline;
  const key = issues.join("\n");
  if ($("issues").dataset.key !== key) {
    $("issues").dataset.key = key;
    $("issues").replaceChildren(...issues.map((t) => el("li", { textContent: t })));
  }
  document.title = level === "ok" ? "Monitor" : `${headline} | Monitor`;
  $("favicon").href = "data:image/svg+xml," + encodeURIComponent(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect width="16" height="16" rx="4" fill="${BAND[level]}"/></svg>`);
}

function render(d) {
  const sys = d.system;
  const issues = d.issues.map((i) => i.text);
  if (d.level === "ok") {
    issues.push(d.sites.length ? `${d.sites.length === 1 ? "Site" : `${d.sites.length} sitenin tamamı`} çalışıyor, sunucuda yeterli kaynak var.` : "Sunucuda yeterli kaynak var.");
  }
  setBand(d.level, d.headline, issues);
  $("host").textContent = sys.host;
  $("main").hidden = false;

  if (rows.length !== d.sites.length) {
    rows = d.sites.map((s) => new SiteRow(s.buckets.length));
    $("sites").replaceChildren(...rows.map((r) => r.node));
  }
  $("sites").hidden = !d.sites.length;
  $("no-sites").hidden = d.sites.length > 0;
  d.sites.forEach((s, i) => rows[i].update(s, d.start, d.end));

  $("cpu-now").textContent = pct(sys.cpu);
  $("cpu-note").textContent = `${sys.cores} çekirdek, yük ${sys.load.map((v) => n2.format(v)).join(" / ")}`;
  $("mem-now").textContent = pct(sys.mem);
  $("mem-note").textContent = `${bytes(sys.memUsed)} / ${bytes(sys.memTotal)}`;
  charts.cpu.update(d.history.cpu, d.start, d.end);
  charts.mem.update(d.history.mem, d.start, d.end);
  $("disks").replaceChildren(...sys.disks.map(disk));
  $("disks").hidden = !sys.disks.length;

  $("no-outages").hidden = d.outages.length > 0;
  $("outages-box").hidden = !d.outages.length;
  $("outages").replaceChildren(...d.outages.map((o) => row([
    o.site, dayClock.format(o.start * 1000),
    o.end ? duration(o.end - o.start) : `${duration(Math.max(0, d.now - o.start))}, sürüyor`, o.reason])));
  renderTelegram(d.telegram);
  if ($("data").open) renderTable(d);
}

function disk(d) {
  const level = d.pct >= 95 ? "critical" : d.pct >= 85 ? "warn" : "";
  const fill = el("i");
  fill.style.width = `${d.pct}%`;
  const meter = el("div", { className: `meter ${level}` }, fill);
  set(meter, { role: "meter", "aria-label": `${d.path} disk doluluğu`, "aria-valuenow": Math.round(d.pct), "aria-valuemin": 0, "aria-valuemax": 100 });
  return el("li", {}, el("div", {}, el("strong", { textContent: "Disk " + d.path })), meter,
    el("span", { textContent: d.error ? "Okunamadı" : `${pct(Math.floor(d.pct))} dolu, ${bytes(d.used)} / ${bytes(d.total)}` }));
}

function row(cells, tag = "td") { return el("tr", {}, ...cells.map((c) => el(tag, { textContent: c }))); }

function renderTable(d) {
  $("data-head").replaceChildren(row(["Saat", "İşlemci", "Bellek", ...d.sites.map((s) => s.name)], "th"));
  const n = d.sites[0]?.buckets.length ?? d.history.cpu.length / 2;
  const per = d.history.cpu.length / n, step = (d.end - d.start) / n;
  const avg = (a, i) => {
    const v = a.slice(i * per, (i + 1) * per).filter((x) => x !== null);
    return v.length ? pct(v.reduce((x, y) => x + y) / v.length, n1) : "–";
  };
  const out = [];
  for (let i = n - 1; i >= 0; i--) {
    const empty = d.history.cpu.slice(i * per, (i + 1) * per).every((x) => x === null) && d.sites.every((s) => !s.buckets[i].ok && !s.buckets[i].fail);
    if (empty) continue;
    out.push(row([time(d.start + i * step), avg(d.history.cpu, i), avg(d.history.mem, i), ...d.sites.map((s) => {
      const b = s.buckets[i];
      return [b.ms !== null && `${n0.format(b.ms)} ms`, b.fail && `${b.fail} hata`].filter(Boolean).join(", ") || "–";
    })]));
  }
  $("data-body").replaceChildren(...out);
}

/* Kayıtlar: durum yanıtındaki sürüm değişince yeniden istenir. */
const LOG_PAGE = 30;
const dayName = new Intl.DateTimeFormat("tr-TR", { day: "numeric", month: "long", weekday: "long" });
let events = [], eventsVersion = null, logLimit = LOG_PAGE;

async function loadEvents(version) {
  if (version === eventsVersion) return;
  const res = await fetch("api/events");
  if (!res.ok) return; // sonraki yenilemede tekrar denenir
  events = await res.json();
  eventsVersion = version;
  renderLog();
}

function dayLabel(date) {
  const d = new Date();
  if (date.toDateString() === d.toDateString()) return "Bugün";
  d.setDate(d.getDate() - 1);
  return date.toDateString() === d.toDateString() ? "Dün" : dayName.format(date);
}

function renderLog() {
  const kind = document.querySelector("[name=kind]:checked").value;
  const match = events.filter((e) => !kind || e.kind === kind);
  const out = [];
  let day = null, list = null;
  for (const e of match.slice(0, logLimit)) {
    const date = new Date(e.at * 1000), label = dayLabel(date);
    if (label !== day) {
      day = label;
      list = el("ol");
      out.push(el("h3", { textContent: label }), list);
    }
    const icon = svg("svg", { width: 16, height: 16, viewBox: "0 0 16 16", role: "img" });
    setIcon(icon, e.level, EVENT_TEXT[e.level]);
    list.append(el("li", {}, el("time", { textContent: clock.format(date), dateTime: date.toISOString() }), icon, el("span", { textContent: e.text })));
  }
  if (!out.length) out.push(el("p", { className: "empty", textContent: "Bu türde kayıt yok." }));
  $("log").replaceChildren(...out);
  $("log-more").hidden = match.length <= logLimit;
}

function renderTelegram(t) {
  $("telegram").textContent = !t.enabled
    ? "Telegram bildirimleri kapalı. Açmak için config.json içindeki telegram alanını doldurup servisi yeniden başlatın."
    : t.error ? `Son Telegram bildirimi gönderilemedi: ${t.error}.` : "Site ve sunucu olayları Telegram'a da gönderiliyor.";
}

for (const input of document.querySelectorAll("[name=kind]")) {
  input.addEventListener("change", () => { logLimit = LOG_PAGE; renderLog(); });
}
$("log-more").addEventListener("click", () => { logLimit += LOG_PAGE; renderLog(); });

/* Yenileme */
let timer = 0, request = null;
async function refresh() {
  clearTimeout(timer);
  request?.abort();
  const mine = request = new AbortController();
  const timeout = setTimeout(() => mine.abort(), 10000);
  try {
    const res = await fetch(`api/status?range=${range}`, { signal: mine.signal });
    if (res.status === 401) { location.reload(); return; }
    if (!res.ok) throw new Error(res.status);
    const data = await res.json();
    if (mine !== request) return;
    last = data;
    render(data);
    loadEvents(data.eventsVersion).catch(console.error);
    $("updated").textContent = `Sunucu ${duration(data.system.uptime)} süredir açık. Son güncelleme ${new Date().toLocaleTimeString("tr-TR")}`;
  } catch (e) {
    if (mine !== request) return;
    console.error(e);
    setBand("pending", "Monitor'a ulaşılamıyor", [last ? "Aşağıdaki değerler eski. Bağlantı yeniden deneniyor." : "Bağlantı yeniden deneniyor."]);
  } finally {
    clearTimeout(timeout);
    if (mine === request) {
      $("body").classList.remove("busy");
      if (!document.hidden) timer = setTimeout(refresh, REFRESH_MS);
    }
  }
}

for (const input of document.querySelectorAll("[name=range]")) {
  input.checked = input.value === range;
  input.addEventListener("change", () => {
    range = input.value;
    try { localStorage.setItem("monitor-range", range); } catch { /* önemli değil */ }
    $("body").classList.add("busy");
    refresh();
  });
}
$("data").addEventListener("toggle", () => { if ($("data").open && last) renderTable(last); });
document.addEventListener("visibilitychange", () => { if (document.hidden) clearTimeout(timer); else refresh(); });
refresh();
