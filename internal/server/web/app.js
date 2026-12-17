"use strict";

const $ = (s) => document.querySelector(s);
const STATUS = { queued: "รอคิว", downloading: "กำลังโหลด…", done: "บันทึกแล้ว", failed: "ล้มเหลว" };
const WSTATUS = { never: "ยังไม่เคย sync", running: "กำลัง sync…", ok: "สำเร็จ", failed: "ล้มเหลว" };
const savePolls = new Map(); // save id -> card
let watchTimer = null;
let syncPlatforms = []; // platforms whose scraper is switched on

async function api(path, opts) {
  const res = await fetch(path, opts);
  if (res.status === 204) return {};
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(body.error || `HTTP ${res.status}`);
  return body;
}
const post = (path, data, method = "POST") =>
  api(path, { method, headers: { "Content-Type": "application/json" }, body: data ? JSON.stringify(data) : undefined });

function fmtDate(iso) {
  if (!iso || iso.startsWith("0001")) return "";
  return new Date(iso).toLocaleString("th-TH", { dateStyle: "medium", timeStyle: "short" });
}
function ago(iso) {
  if (!iso) return "";
  const m = Math.round((Date.now() - new Date(iso)) / 60000);
  if (m < 1) return "เมื่อสักครู่";
  if (m < 60) return `${m} นาทีที่แล้ว`;
  if (m < 1440) return `${Math.round(m / 60)} ชม.ที่แล้ว`;
  return fmtDate(iso);
}
function until(iso) {
  const m = Math.round((new Date(iso) - Date.now()) / 60000);
  if (m <= 0) return "ถึงคิวแล้ว";
  if (m < 60) return `อีก ${m} นาที`;
  return `อีก ${Math.round(m / 60)} ชม.`;
}
function every(min) {
  return min % 1440 === 0 ? (min === 1440 ? "วันละครั้ง" : `ทุก ${min / 1440} วัน`) : min % 60 === 0 ? `ทุก ${min / 60} ชม.` : `ทุก ${min} นาที`;
}

/* ---------- cards ---------- */

function setBadge(card, save) {
  const badge = card.querySelector(".badge");
  const btn = card.querySelector(".save");
  const err = card.querySelector(".err");
  const st = save ? save.status : "";
  badge.className = "badge " + st;
  badge.textContent = st ? STATUS[st] : "ยังไม่บันทึก";
  badge.title = save && save.file_path ? save.file_path : "";
  btn.hidden = st === "done";
  btn.disabled = st === "queued" || st === "downloading";
  btn.textContent = st === "failed" ? "ลองใหม่" : "บันทึกลงเครื่อง";
  err.textContent = save && save.error ? save.error : "";
  if (st === "queued" || st === "downloading") savePolls.set(save.id, card);
}

function renderCard(item, local) {
  const card = $("#card-tpl").content.firstElementChild.cloneNode(true);
  const a = card.querySelector(".thumb");
  const img = card.querySelector("img");
  img.onerror = () => img.remove();
  const platforms = [item.platform, ...(item.also_on || []).map((a) => a.platform)];
  card.querySelector(".type").textContent = `${[...new Set(platforms)].join(" + ")} · ${item.media_type === "image" ? "รูป" : "วิดีโอ"}`;
  renderAlso(card.querySelector(".also"), item);
  card.querySelector(".new").hidden = !item.is_new;
  if (local && item.save && item.save.status === "done") {
    // library: preview and open the downloaded file, not the original post
    const src = `/api/saves/${item.save.id}/files/0`;
    if (item.media_type === "video") {
      const v = document.createElement("video");
      v.muted = true; v.preload = "metadata"; v.src = src + "#t=0.1";
      v.onerror = () => { v.replaceWith(img); img.src = `/api/items/${item.id}/thumb`; };
      img.replaceWith(v);
    } else {
      img.src = src;
    }
    a.removeAttribute("target");
    a.href = "#";
    a.onclick = (e) => { e.preventDefault(); openViewer(item); };
  } else {
    a.href = item.url;
    if (item.has_thumb || item.thumb_url) img.src = `/api/items/${item.id}/thumb`; else img.remove();
  }
  const author = card.querySelector(".author");
  if (item.author) {
    author.textContent = "@" + item.author;
    author.className = "author link";
    author.title = "ดูเฉพาะโพสต์ของ @" + item.author;
    author.onclick = () => {
      if (local) { $("#library-author").value = item.author; loadLibrary(); }
      else { $("#author").value = item.author; doSearch(); }
    };
  }
  renderLabels(card, item, local);
  const t = card.querySelector("time");
  t.textContent = fmtDate(item.posted_at);
  t.dateTime = item.posted_at || "";
  card.querySelector(".caption").textContent = item.caption;
  const tags = card.querySelector(".tags");
  for (const h of item.hashtags.slice(0, 8)) {
    const b = document.createElement("button");
    b.className = "tag";
    b.textContent = "#" + h;
    b.onclick = () => { $("#q").value = "#" + h; show("search"); doSearch(); };
    tags.append(b);
  }
  card.querySelector(".save").onclick = async () => {
    try { setBadge(card, await api(`/api/items/${item.id}/save`, { method: "POST" })); }
    catch (e) { card.querySelector(".err").textContent = e.message; }
  };
  setBadge(card, item.save);
  return card;
}

// the same clip on other platforms: open it there, or split it off when the
// automatic match was wrong
function renderAlso(box, item) {
  const alts = item.also_on || [];
  box.hidden = !alts.length;
  box.replaceChildren();
  if (!alts.length) return;
  box.append("คลิปเดียวกันบน ");
  for (const a of alts) {
    const link = document.createElement("a");
    link.href = a.url; link.target = "_blank"; link.rel = "noopener noreferrer";
    link.textContent = a.platform + (a.saved ? " ✓" : "");
    link.title = a.saved ? "บันทึกโพสต์นี้ไว้แล้ว" : "";
    const split = document.createElement("button");
    split.className = "split"; split.textContent = "✕";
    split.title = "ไม่ใช่คลิปเดียวกัน: แยกเป็นการ์ดของตัวเอง";
    split.onclick = async () => {
      split.disabled = true;
      try { await api(`/api/items/${a.id}/split`, { method: "POST" }); refreshCurrent(); }
      catch (e) { box.closest(".card").querySelector(".err").textContent = e.message; split.disabled = false; }
    };
    box.append(link, split, " ");
  }
}

function refreshCurrent() {
  if (!$("#library-view").hidden) loadLibrary(); else doSearch();
}

// labels: chips on every card; the library can add and remove them
function renderLabels(card, item, editable) {
  const box = card.querySelector(".labels");
  const update = async (req) => {
    try {
      Object.assign(item, await req);
      renderLabels(card, item, editable);
      loadLabels();
    } catch (e) { card.querySelector(".err").textContent = e.message; }
  };
  box.replaceChildren(...item.labels.map((l) => {
    const chip = document.createElement("button");
    chip.className = "chip";
    chip.title = "ดูคลิปที่มีป้ายนี้";
    chip.textContent = l.name;
    chip.onclick = () => { $("#library-label").value = l.id; show("library"); };
    if (editable) {
      const x = document.createElement("span");
      x.className = "x";
      x.textContent = "✕";
      x.title = "เอาป้ายออก";
      x.onclick = (e) => { e.stopPropagation(); update(api(`/api/items/${item.id}/labels/${l.id}`, { method: "DELETE" })); };
      chip.append(x);
    }
    return chip;
  }));
  if (!editable) return;
  const add = document.createElement("input");
  add.className = "label-add";
  add.placeholder = "+ ป้าย";
  add.setAttribute("list", "label-list");
  add.onkeydown = (e) => {
    if (e.key !== "Enter") return;
    e.preventDefault();
    const name = add.value.trim();
    if (name) update(post(`/api/items/${item.id}/labels`, { name }));
  };
  box.append(add);
}

async function loadLabels() {
  const { labels } = await api("/api/labels");
  const sel = $("#library-label");
  const cur = sel.value;
  sel.replaceChildren(new Option("ทุกป้าย", ""), new Option("ยังไม่มีป้าย", "none"),
    ...labels.map((l) => new Option(`${l.name} (${l.count})`, l.id)));
  sel.value = [...sel.options].some((o) => o.value === cur) ? cur : "";
  $("#label-list").replaceChildren(...labels.map((l) => new Option(l.name)));
  $("#label-tools").hidden = !+sel.value;
  return labels;
}

async function loadAuthors(list, platform, saved) {
  try {
    const { authors } = await api("/api/authors?" + new URLSearchParams({ platform, saved: saved ? "1" : "" }));
    $(list).replaceChildren(...authors.map((a) => new Option(a)));
  } catch { /* suggestions only */ }
}

// date and author filters shared by search and library
function filterParams(params, prefix) {
  const author = $(`#${prefix}author`).value.trim().replace(/^@/, "");
  if (author) params.set("author", author);
  const from = $(`#${prefix}from`).value, to = $(`#${prefix}to`).value;
  if (from) params.set("from", from);
  if (to) params.set("to", to);
  return params;
}

function render(grid, items, local = false) {
  grid.replaceChildren(...items.map((it) => renderCard(it, local)));
}

/* ---------- search (from the database) ---------- */

async function doSearch(ev) {
  ev && ev.preventDefault();
  const msg = $("#search-msg");
  const q = $("#q").value.trim();
  const platform = $("#platform").value;
  const params = filterParams(new URLSearchParams({ q, platform, sort: $("#search-sort").value }), "");
  if ($("#only-new").checked) params.set("new", "1");
  if ($("#split-dups").checked) params.set("dups", "split");
  try {
    const res = await api("/api/items?" + params);
    render($("#search-grid"), res.items);
    msg.className = "msg";
    msg.textContent = `${res.items.length} รายการ`;
    renderBanner(q, platform, res.watch, res.watches);
  } catch (e) {
    msg.className = "msg error";
    msg.textContent = e.message;
  }
}

// search on all platforms: follow on every platform at once, or sync them all
function renderAllBanner(b, text, q, watches) {
  const missing = syncPlatforms.filter((p) => !watches.some((w) => w.platform === p));
  const running = watches.some(busy);
  const parts = watches.map((w) => `${w.platform} ${w.last_run_at ? ago(w.last_run_at) : "ยังไม่เคย sync"}`);
  text.textContent = running ? `กำลัง sync “${q}”… (อาจใช้ 1–3 นาที)`
    : watches.length ? `ติดตามอยู่ · ${parts.join(" · ")}` : `ยังไม่ได้ติดตาม “${q}” จึงเห็นเฉพาะโพสต์ที่เคย sync มาจากคำอื่น`;
  if (running) { b._poll = setTimeout(doSearch, 3000); return; }
  if (missing.length) {
    const btn = document.createElement("button");
    btn.textContent = watches.length ? `ติดตามเพิ่มบน ${missing.join(", ")}` : "ติดตามทุกแพลตฟอร์ม + sync ตอนนี้";
    btn.onclick = async () => {
      btn.disabled = true;
      try { await post("/api/watches", { platforms: missing, query: q, sync_now: true }); doSearch(); }
      catch (e) { text.textContent = e.message; btn.disabled = false; }
    };
    b.append(btn);
  }
  const syncable = watches.filter(canSync);
  if (syncable.length) {
    const btn = document.createElement("button");
    btn.textContent = "Sync ตอนนี้";
    btn.onclick = async () => { btn.disabled = true; await Promise.all(syncable.map((w) => post(`/api/watches/${w.id}/sync`))); doSearch(); };
    b.append(btn);
  }
}

function renderBanner(q, platform, watch, watches) {
  const b = $("#watch-banner");
  clearTimeout(b._poll);
  if (!q) { b.hidden = true; return; }
  b.hidden = false;
  b.replaceChildren();
  const text = document.createElement("span");
  b.append(text);
  if (!platform) {
    renderAllBanner(b, text, q, watches || []);
    return;
  }
  if (!syncPlatforms.includes(platform)) {
    text.textContent = `sync ${platform} ปิดอยู่ แสดงเฉพาะโพสต์ที่เคย sync ไว้`;
    return;
  }
  if (!watch) {
    text.textContent = `ยังไม่ได้ติดตาม “${q}” บน ${platform} จึงเห็นเฉพาะโพสต์ที่เคย sync มาจากคำอื่น`;
    const btn = document.createElement("button");
    btn.textContent = "ติดตาม + sync ตอนนี้";
    btn.onclick = async () => {
      btn.disabled = true;
      try {
        await post("/api/watches", { platform, query: q, sync_now: true });
        doSearch();
      } catch (e) { text.textContent = e.message; btn.disabled = false; }
    };
    b.append(btn);
    return;
  }
  const busy = watch.queued || watch.last_status === "running";
  text.textContent = busy
    ? `กำลัง sync “${watch.query}”… (อาจใช้ 1–3 นาที)`
    : `ติดตามอยู่ · sync ล่าสุด ${watch.last_run_at ? ago(watch.last_run_at) : "ยังไม่เคย"}` +
      (watch.last_status === "failed" ? ` · ล้มเหลว: ${watch.last_error}` : "");
  if (!busy) {
    const btn = document.createElement("button");
    btn.textContent = "Sync ตอนนี้";
    btn.onclick = async () => { btn.disabled = true; await post(`/api/watches/${watch.id}/sync`); doSearch(); };
    b.append(btn);
  } else {
    b._poll = setTimeout(doSearch, 3000); // refresh results when the sync ends
  }
}

/* ---------- watches ---------- */

async function loadWatches() {
  const msg = $("#watch-msg");
  let res;
  try { res = await api("/api/watches"); } catch (e) { msg.className = "msg error"; msg.textContent = e.message; return; }
  const tbody = $("#watch-table tbody");
  tbody.replaceChildren(...groupWatches(res.watches).map(watchRow));
  msg.className = "msg";
  msg.textContent = res.watches.length ? "" : "ยังไม่มีรายการติดตาม เพิ่ม #hashtag หรือคำค้นด้านบน";
  clearTimeout(watchTimer);
  if (res.watches.some((w) => w.queued || w.last_status === "running")) watchTimer = setTimeout(loadWatches, 3000);
}

function cell(...nodes) {
  const td = document.createElement("td");
  td.append(...nodes);
  return td;
}
function span(text, cls) {
  const s = document.createElement("div");
  s.textContent = text;
  if (cls) s.className = cls;
  return s;
}
function button(text, onclick, cls) {
  const b = document.createElement("button");
  b.textContent = text;
  b.onclick = onclick;
  if (cls) b.className = cls;
  return b;
}
function toggle(checked, onchange) {
  const i = document.createElement("input");
  i.type = "checkbox";
  i.checked = checked;
  i.onchange = () => onchange(i.checked);
  return i;
}

// one row per query: the watches of the same query on each platform together
function groupWatches(watches) {
  const groups = new Map();
  for (const w of watches) {
    const k = w.query.toLowerCase();
    if (!groups.has(k)) groups.set(k, []);
    groups.get(k).push(w);
  }
  return [...groups.values()];
}

const busy = (w) => w.queued || w.last_status === "running";
const canSync = (w) => syncPlatforms.includes(w.platform);

function platformStatus(w) {
  const st = w.queued && w.last_status !== "running" ? "queued" : w.last_status;
  const box = document.createElement("div");
  box.className = "pstat" + (w.enabled ? "" : " off");
  const head = span(`${w.platform} · ${st === "queued" ? "รอคิว sync" : WSTATUS[st] || st}`, "st-" + st);
  box.append(head);
  if (w.last_run_at) box.append(span(ago(w.last_run_at), "sub"));
  if (w.last_status === "failed" && w.last_error) box.append(span(w.last_error, "bad"));
  if (!canSync(w)) box.append(span("ปิด sync อยู่ (ตั้งใน .env)", "bad"));
  return box;
}

function same(ws, key) {
  return ws.every((w) => w[key] === ws[0][key]);
}

function watchRow(ws) {
  const tr = document.createElement("tr");
  const query = ws[0].query;
  const patchAll = async (data) => {
    await Promise.all(ws.map((w) => post(`/api/watches/${w.id}`, data, "PATCH")));
    loadWatches();
  };

  const interval = document.createElement("select");
  for (const [v, t] of [[60, "1 ชม."], [180, "3 ชม."], [360, "6 ชม."], [720, "12 ชม."], [1440, "วันละครั้ง"]]) interval.append(new Option(t, v));
  for (const w of ws) if (![...interval.options].some((o) => +o.value === w.interval_minutes)) interval.append(new Option(every(w.interval_minutes), w.interval_minutes));
  if (same(ws, "interval_minutes")) interval.value = ws[0].interval_minutes;
  else { interval.prepend(new Option("ต่างกัน", "")); interval.value = ""; }
  interval.onchange = () => interval.value && patchAll({ interval_minutes: +interval.value });

  // posts per sync: Instagram pages 50 at a time, so more than 30 costs a few more API calls
  const maxItems = document.createElement("input");
  Object.assign(maxItems, { type: "number", min: 1, max: 500, className: "max-items", title: "จำนวนโพสต์ต่อรอบ (1–500)" });
  maxItems.value = same(ws, "max_items") ? ws[0].max_items : "";
  if (!same(ws, "max_items")) maxItems.placeholder = "ต่างกัน";
  maxItems.onchange = () => {
    const n = +maxItems.value;
    if (Number.isInteger(n) && n >= 1 && n <= 500) patchAll({ max_items: n });
    else maxItems.value = ws[0].max_items;
  };
  const maxLabel = document.createElement("label");
  maxLabel.className = "sub";
  maxLabel.append("ครั้งละ ", maxItems, " โพสต์");

  const statuses = cell(...ws.map(platformStatus));
  // platforms not followed yet for this query: one click adds them with the same settings
  const missing = syncPlatforms.filter((p) => !ws.some((w) => w.platform === p));
  for (const p of missing) {
    statuses.append(button(`+ ${p}`, async (e) => {
      e.target.disabled = true;
      await post("/api/watches", { platforms: [p], query, interval_minutes: ws[0].interval_minutes, max_items: ws[0].max_items, auto_download: ws[0].auto_download, auto_media: ws[0].auto_media, auto_max_age_days: ws[0].auto_max_age_days, sync_now: true });
      loadWatches();
    }, "small"));
  }

  const next = ws.filter((w) => w.enabled).map((w) => w.next_run_at).sort()[0];
  const view = button(query, () => { $("#platform").value = ""; $("#q").value = query; show("search"); doSearch(); }, "link");
  const items = ws.reduce((n, w) => n + w.item_count, 0);
  const fresh = ws.reduce((n, w) => n + w.new_count, 0);
  const mixed = (key) => (same(ws, key) ? "" : " (บางแพลตฟอร์ม)");
  const syncable = ws.filter(canSync);

  const syncBtn = button("Sync", async (e) => {
    e.target.disabled = true;
    await Promise.all(syncable.filter((w) => !busy(w)).map((w) => post(`/api/watches/${w.id}/sync`)));
    loadWatches();
  });
  syncBtn.disabled = !syncable.some((w) => !busy(w));
  tr.append(
    cell(view, maxLabel),
    statuses,
    cell(interval),
    cell(span(`${items}`), fresh ? span(`ใหม่ ${fresh}`, "sub") : ""),
    cell(span(next ? until(next) : "ปิดอยู่", "sub")),
    autoCell(ws, patchAll, mixed),
    cell(toggle(ws.some((w) => w.enabled), (v) => patchAll({ enabled: v })), span(mixed("enabled"), "sub")),
    cell(
      syncBtn,
      button("ประวัติ", () => showRuns(ws)),
      button("ลบ", async () => {
        if (!confirm(`เลิกติดตาม ${query} ทุกแพลตฟอร์ม? (โพสต์ที่เก็บไว้ยังอยู่)`)) return;
        await Promise.all(ws.map((w) => api(`/api/watches/${w.id}`, { method: "DELETE" })));
        loadWatches();
      }),
    ),
  );
  return tr;
}

const AUTO_MEDIA = [["all", "ทุกประเภท"], ["video", "เฉพาะวิดีโอ"], ["image", "เฉพาะรูป"]];
const AUTO_AGE = [[0, "ทุกอายุโพสต์"], [1, "ไม่เกิน 1 วัน"], [3, "ไม่เกิน 3 วัน"], [7, "ไม่เกิน 7 วัน"], [30, "ไม่เกิน 30 วัน"]];

// a select for one auto-download rule; platforms with different values show "ต่างกัน"
function ruleSelect(ws, key, choices, onpick) {
  const sel = document.createElement("select");
  sel.className = "small";
  for (const [v, t] of choices) sel.append(new Option(t, v));
  for (const w of ws) if (![...sel.options].some((o) => o.value === String(w[key]))) sel.append(new Option(`${w[key]} วัน`, w[key]));
  if (same(ws, key)) sel.value = String(ws[0][key]);
  else { sel.prepend(new Option("ต่างกัน", "")); sel.value = ""; }
  sel.onchange = () => sel.value !== "" && onpick(sel.value);
  return sel;
}

// auto-download: on/off plus its rules (media type, post age)
function autoCell(ws, patchAll, mixed) {
  const on = ws.some((w) => w.auto_download);
  const td = cell(toggle(on, (v) => patchAll({ auto_download: v })), span(mixed("auto_download"), "sub"));
  if (on) {
    td.append(
      ruleSelect(ws, "auto_media", AUTO_MEDIA, (v) => patchAll({ auto_media: v })),
      ruleSelect(ws, "auto_max_age_days", AUTO_AGE, (v) => patchAll({ auto_max_age_days: +v })),
    );
  }
  return td;
}

async function showRuns(ws) {
  const all = await Promise.all(ws.map(async (w) => (await api(`/api/watches/${w.id}/runs`)).runs.map((r) => ({ ...r, platform: w.platform }))));
  const runs = all.flat().sort((a, b) => b.started_at.localeCompare(a.started_at)).slice(0, 30);
  $("#runs-title").textContent = `ประวัติ sync: ${ws[0].query}`;
  $("#runs-body").replaceChildren(...runs.map((r) => {
    const tr = document.createElement("tr");
    tr.append(cell(fmtDate(r.started_at)), cell(r.platform), cell(span(WSTATUS[r.status] || r.status, "st-" + r.status)), cell(String(r.found)), cell(String(r.new_count)), cell(String(r.auto_queued || 0)), cell(span(r.error || "", "bad")));
    return tr;
  }));
  $("#runs-dialog").showModal();
}

function chosenPlatforms() {
  return [...document.querySelectorAll("#w-platforms input[data-platform]:checked")].map((i) => i.dataset.platform);
}

function renderPlatformChecks() {
  const box = $("#w-platforms");
  $("#watch-form button[type=submit]").disabled = !syncPlatforms.length;
  if (!syncPlatforms.length) {
    box.replaceChildren(span("ยังไม่ได้เปิด sync แพลตฟอร์มไหน: ตั้ง TIKTOK_ENABLED=true ใน .env แล้วรีสตาร์ท", "bad"));
    return;
  }
  const all = document.createElement("label");
  all.className = "check";
  const allBox = document.createElement("input");
  allBox.type = "checkbox";
  allBox.checked = true;
  all.append(allBox, "ทั้งหมด");
  box.replaceChildren(all);
  const boxes = syncPlatforms.map((p) => {
    const l = document.createElement("label");
    l.className = "check";
    const i = document.createElement("input");
    i.type = "checkbox";
    i.checked = true;
    i.dataset.platform = p;
    l.append(i, p);
    box.append(l);
    return i;
  });
  allBox.onchange = () => boxes.forEach((b) => (b.checked = allBox.checked));
  boxes.forEach((b) => (b.onchange = () => (allBox.checked = boxes.every((x) => x.checked))));
}

async function addWatch(ev) {
  ev.preventDefault();
  const msg = $("#watch-msg");
  const platforms = chosenPlatforms();
  if (!platforms.length) { msg.className = "msg error"; msg.textContent = "เลือกอย่างน้อย 1 แพลตฟอร์ม"; return; }
  try {
    await post("/api/watches", {
      platforms, query: $("#w-query").value,
      interval_minutes: +$("#w-interval").value, max_items: +$("#w-max").value,
      auto_download: $("#w-auto").checked, auto_media: $("#w-auto-media").value,
      auto_max_age_days: +$("#w-auto-age").value, sync_now: true,
    });
    $("#w-query").value = "";
    loadWatches();
  } catch (e) {
    msg.className = "msg error";
    msg.textContent = e.message;
  }
}

/* ---------- library ---------- */

async function loadLibrary(ev) {
  ev && ev.preventDefault();
  const msg = $("#library-msg");
  const platform = $("#library-platform").value;
  const label = $("#library-label").value;
  const params = filterParams(new URLSearchParams({ status: "saved", platform, q: $("#hashtag").value, sort: $("#library-sort").value, label }), "library-");
  $("#label-tools").hidden = !+label;
  loadAuthors("#library-author-list", platform, true);
  try {
    const res = await api("/api/items?" + params);
    render($("#library-grid"), res.items, true);
    msg.className = "msg";
    msg.textContent = `ดาวน์โหลดแล้ว ${res.items.length} รายการ`;
  } catch (e) {
    msg.className = "msg error";
    msg.textContent = e.message;
  }
}

async function openViewer(item) {
  const box = $("#viewer");
  const stage = $("#viewer-stage");
  const info = $("#viewer-info");
  stage.replaceChildren();
  info.textContent = "กำลังเปิด…";
  box.hidden = false;
  let files;
  try {
    files = (await api(`/api/saves/${item.save.id}/files`)).files;
  } catch (e) {
    info.textContent = e.message;
    return;
  }
  let i = 0;
  const showFile = () => {
    const f = files[i];
    let el;
    if (f.kind === "video") {
      el = document.createElement("video");
      el.controls = true; el.autoplay = true; el.playsInline = true; el.src = f.url;
    } else if (f.kind === "image") {
      el = document.createElement("img"); el.src = f.url;
    } else {
      el = document.createElement("a");
      el.textContent = "เปิดไฟล์ " + f.name; el.target = "_blank"; el.href = f.url;
    }
    stage.replaceChildren(el);
    info.textContent = (files.length > 1 ? `${i + 1}/${files.length} · ` : "") + f.name;
  };
  $("#viewer-prev").hidden = $("#viewer-next").hidden = files.length < 2;
  $("#viewer-prev").onclick = () => { i = (i - 1 + files.length) % files.length; showFile(); };
  $("#viewer-next").onclick = () => { i = (i + 1) % files.length; showFile(); };
  showFile();
}

function closeViewer() {
  $("#viewer").hidden = true;
  $("#viewer-stage").replaceChildren(); // stops playback
}

/* ---------- shell ---------- */

function show(view) {
  document.querySelectorAll(".tab").forEach((t) => t.classList.toggle("active", t.dataset.view === view));
  for (const v of ["search", "watches", "library"]) $(`#${v}-view`).hidden = v !== view;
  if (view === "watches") loadWatches(); else clearTimeout(watchTimer);
  if (view === "library") loadLabels().then(() => loadLibrary());
}

async function pollSaves() {
  for (const [id, card] of [...savePolls]) {
    savePolls.delete(id);
    try { setBadge(card, await api(`/api/saves/${id}`)); } catch { savePolls.set(id, card); }
  }
}

// warns before INSTAGRAM_TOKEN expires; Instagram sync fails silently after that
function renderTokenBanner(st) {
  const b = $("#token-banner");
  b.hidden = !st || st.state === "ok" || st.state === "unknown" && !st.checked_at;
  if (b.hidden) return;
  b.className = `banner token ${st.state}`;
  b.textContent = (st.state === "expired" ? "⛔ " : "⚠️ ") + "Instagram: " + st.message;
}

async function pollToken() {
  try {
    renderTokenBanner((await api("/api/config")).instagram_token);
  } catch {}
}

async function init() {
  document.querySelectorAll(".tab").forEach((t) => (t.onclick = () => show(t.dataset.view)));
  $("#search-form").onsubmit = doSearch;
  $("#watch-form").onsubmit = addWatch;
  $("#w-auto").onchange = () => ($("#w-auto-rules").hidden = !$("#w-auto").checked);
  $("#library-form").onsubmit = loadLibrary;
  $("#library-label").onchange = loadLibrary;
  $("#platform").onchange = () => loadAuthors("#author-list", $("#platform").value, false);
  for (const [form, prefix, run] of [["#search-form", "", doSearch], ["#library-form", "library-", loadLibrary]]) {
    $(form + " .clear-filters").onclick = () => {
      for (const f of ["author", "from", "to"]) $(`#${prefix}${f}`).value = "";
      if (prefix) $("#library-label").value = "";
      run();
    };
  }
  $("#label-rename").onclick = async () => {
    const sel = $("#library-label");
    const old = sel.selectedOptions[0].text.replace(/ \(\d+\)$/, "");
    const name = prompt("ชื่อป้ายใหม่", old);
    if (!name || name.trim() === old) return;
    try { await post(`/api/labels/${sel.value}`, { name }, "PATCH"); await loadLabels(); loadLibrary(); }
    catch (e) { $("#library-msg").className = "msg error"; $("#library-msg").textContent = e.message; }
  };
  $("#label-delete").onclick = async () => {
    const sel = $("#library-label");
    if (!confirm(`ลบป้าย “${sel.selectedOptions[0].text}”? (คลิปและไฟล์ยังอยู่ แค่เอาป้ายออก)`)) return;
    await api(`/api/labels/${sel.value}`, { method: "DELETE" });
    sel.value = "";
    await loadLabels();
    loadLibrary();
  };
  $("#viewer-close").onclick = closeViewer;
  $("#viewer").onclick = (e) => { if (e.target.id === "viewer") closeViewer(); };
  document.addEventListener("keydown", (e) => {
    if ($("#viewer").hidden) return;
    if (e.key === "Escape") closeViewer();
    if (e.key === "ArrowLeft") $("#viewer-prev").click();
    if (e.key === "ArrowRight") $("#viewer-next").click();
  });
  const cfg = await api("/api/config");
  syncPlatforms = cfg.sync_platforms || cfg.platforms;
  for (const p of cfg.platforms) {
    for (const sel of ["#platform", "#library-platform"]) $(sel).append(new Option(p, p));
  }
  renderPlatformChecks();
  loadAuthors("#author-list", "", false);
  loadLabels().catch(() => {});
  $("#footer").textContent = `ไฟล์จะถูกบันทึกที่ ${cfg.download_dir}`;
  renderTokenBanner(cfg.instagram_token);
  setInterval(pollToken, 10 * 60 * 1000);
  setInterval(pollSaves, 2000);
  doSearch();
}

init();
