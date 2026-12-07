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
  card.querySelector(".type").textContent = `${item.platform} · ${item.media_type === "image" ? "รูป" : "วิดีโอ"}`;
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
  card.querySelector(".author").textContent = item.author ? "@" + item.author : "";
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

function render(grid, items, local = false) {
  grid.replaceChildren(...items.map((it) => renderCard(it, local)));
}

/* ---------- search (from the database) ---------- */

async function doSearch(ev) {
  ev && ev.preventDefault();
  const msg = $("#search-msg");
  const q = $("#q").value.trim();
  const platform = $("#platform").value;
  const params = new URLSearchParams({ q, platform, sort: $("#search-sort").value });
  if ($("#only-new").checked) params.set("new", "1");
  try {
    const res = await api("/api/items?" + params);
    render($("#search-grid"), res.items);
    msg.className = "msg";
    msg.textContent = `${res.items.length} รายการ`;
    renderBanner(q, platform, res.watch);
  } catch (e) {
    msg.className = "msg error";
    msg.textContent = e.message;
  }
}

function renderBanner(q, platform, watch) {
  const b = $("#watch-banner");
  clearTimeout(b._poll);
  if (!q) { b.hidden = true; return; }
  b.hidden = false;
  b.replaceChildren();
  const text = document.createElement("span");
  b.append(text);
  if (!platform) {
    text.textContent = "เลือกแพลตฟอร์มเพื่อติดตามและ sync คำนี้";
    return;
  }
  if (!syncPlatforms.includes(platform)) {
    text.textContent = `sync ${platform} ปิดอยู่ (APIFY_ENABLED=false) แสดงเฉพาะโพสต์ที่เคย sync ไว้`;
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
  tbody.replaceChildren(...res.watches.map(watchRow));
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

function watchRow(w) {
  const tr = document.createElement("tr");
  const patch = async (data) => { await post(`/api/watches/${w.id}`, data, "PATCH"); loadWatches(); };
  const st = w.queued && w.last_status !== "running" ? "queued" : w.last_status;
  const status = cell(span(st === "queued" ? "รอคิว sync" : WSTATUS[st] || st, "st-" + st));
  if (w.last_run_at) status.append(span(ago(w.last_run_at), "sub"));
  if (w.last_status === "failed" && w.last_error) status.append(span(w.last_error, "bad"));

  const interval = document.createElement("select");
  for (const [v, t] of [[60, "1 ชม."], [180, "3 ชม."], [360, "6 ชม."], [720, "12 ชม."], [1440, "วันละครั้ง"]]) interval.append(new Option(t, v));
  if (![...interval.options].some((o) => +o.value === w.interval_minutes)) interval.append(new Option(every(w.interval_minutes), w.interval_minutes));
  interval.value = w.interval_minutes;
  interval.onchange = () => patch({ interval_minutes: +interval.value });

  const view = button(w.query, () => { $("#platform").value = w.platform; $("#q").value = w.query; show("search"); doSearch(); }, "link");
  tr.append(
    cell(w.platform),
    cell(view, span(`ครั้งละ ${w.max_items} โพสต์`, "sub")),
    cell(interval),
    cell(span(`${w.item_count}`), w.new_count ? span(`ใหม่ ${w.new_count}`, "sub") : ""),
    status,
    cell(w.enabled ? span(until(w.next_run_at), "sub") : span("ปิดอยู่", "sub")),
    cell(toggle(w.auto_download, (v) => patch({ auto_download: v }))),
    cell(toggle(w.enabled, (v) => patch({ enabled: v }))),
    cell(
      button("Sync", async (e) => { e.target.disabled = true; await post(`/api/watches/${w.id}/sync`); loadWatches(); }),
      button("ประวัติ", () => showRuns(w)),
      button("ลบ", async () => { if (confirm(`เลิกติดตาม ${w.query}? (โพสต์ที่เก็บไว้ยังอยู่)`)) { await api(`/api/watches/${w.id}`, { method: "DELETE" }); loadWatches(); } }),
    ),
  );
  const syncBtn = tr.lastChild.firstChild;
  const off = !syncPlatforms.includes(w.platform);
  syncBtn.disabled = off || w.queued || w.last_status === "running";
  if (off) { syncBtn.title = "ปิด Apify อยู่ (APIFY_ENABLED=false)"; status.append(span("ปิด Apify อยู่ จึงไม่ sync", "bad")); }
  return tr;
}

async function showRuns(w) {
  const res = await api(`/api/watches/${w.id}/runs`);
  $("#runs-title").textContent = `ประวัติ sync: ${w.platform} ${w.query}`;
  $("#runs-body").replaceChildren(...res.runs.map((r) => {
    const tr = document.createElement("tr");
    tr.append(cell(fmtDate(r.started_at)), cell(span(WSTATUS[r.status] || r.status, "st-" + r.status)), cell(String(r.found)), cell(String(r.new_count)), cell(span(r.error || "", "bad")));
    return tr;
  }));
  $("#runs-dialog").showModal();
}

async function addWatch(ev) {
  ev.preventDefault();
  const msg = $("#watch-msg");
  try {
    await post("/api/watches", {
      platform: $("#w-platform").value, query: $("#w-query").value,
      interval_minutes: +$("#w-interval").value, max_items: +$("#w-max").value,
      auto_download: $("#w-auto").checked, sync_now: true,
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
  const params = new URLSearchParams({ status: "saved", platform: $("#library-platform").value, q: $("#hashtag").value, sort: $("#library-sort").value });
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
  if (view === "library") loadLibrary();
}

async function pollSaves() {
  for (const [id, card] of [...savePolls]) {
    savePolls.delete(id);
    try { setBadge(card, await api(`/api/saves/${id}`)); } catch { savePolls.set(id, card); }
  }
}

async function init() {
  document.querySelectorAll(".tab").forEach((t) => (t.onclick = () => show(t.dataset.view)));
  $("#search-form").onsubmit = doSearch;
  $("#watch-form").onsubmit = addWatch;
  $("#library-form").onsubmit = loadLibrary;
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
  for (const p of syncPlatforms) $("#w-platform").append(new Option(p, p));
  $("#footer").textContent = `ไฟล์จะถูกบันทึกที่ ${cfg.download_dir}`;
  setInterval(pollSaves, 2000);
  doSearch();
}

init();
