"use strict";

const $ = (s) => document.querySelector(s);
const STATUS = { queued: "รอคิว", downloading: "กำลังโหลด…", done: "บันทึกแล้ว", failed: "ล้มเหลว" };
const polling = new Map(); // save id -> card

async function api(path, opts) {
  const res = await fetch(path, opts);
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(body.error || `HTTP ${res.status}`);
  return body;
}

function fmtDate(iso) {
  if (!iso || iso.startsWith("0001")) return "";
  return new Date(iso).toLocaleString("th-TH", { dateStyle: "medium", timeStyle: "short" });
}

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
  if (st === "queued" || st === "downloading") polling.set(save.id, card);
}

function renderCard(item) {
  const card = $("#card-tpl").content.firstElementChild.cloneNode(true);
  const a = card.querySelector(".thumb");
  a.href = item.url;
  const img = card.querySelector("img");
  img.onerror = () => img.remove(); // TikTok cover links expire after a while
  if (item.thumb_url) img.src = item.thumb_url; else img.remove();
  card.querySelector(".type").textContent = `${item.platform} · ${item.media_type === "image" ? "รูป" : "วิดีโอ"}`;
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
    b.onclick = () => { $("#hashtag").value = "#" + h; show("library"); loadLibrary(); };
    tags.append(b);
  }
  card.querySelector(".save").onclick = async () => {
    try { setBadge(card, await api(`/api/items/${item.id}/save`, { method: "POST" })); }
    catch (e) { card.querySelector(".err").textContent = e.message; }
  };
  setBadge(card, item.save);
  return card;
}

function render(grid, items) {
  grid.replaceChildren(...items.map(renderCard));
}

async function doSearch(ev) {
  ev && ev.preventDefault();
  const msg = $("#search-msg");
  const params = new URLSearchParams({ q: $("#q").value, platform: $("#platform").value, sort: $("#search-sort").value });
  if ($("#refresh").checked) params.set("refresh", "1");
  msg.className = "msg";
  msg.textContent = "กำลังค้นหา… (ครั้งแรกอาจใช้เวลา 1–2 นาที)";
  const btn = $("#search-form button[type=submit]");
  btn.disabled = true;
  try {
    const res = await api("/api/search?" + params);
    render($("#search-grid"), res.items);
    msg.textContent = `พบ ${res.items.length} รายการ${res.cached ? " (จาก cache ไม่เสียเครดิต)" : ""}`;
  } catch (e) {
    msg.className = "msg error";
    msg.textContent = e.message;
  } finally {
    btn.disabled = false;
  }
}

async function loadLibrary(ev) {
  ev && ev.preventDefault();
  const msg = $("#library-msg");
  const params = new URLSearchParams({ hashtag: $("#hashtag").value.replace(/^#/, ""), status: $("#status").value, sort: $("#library-sort").value });
  try {
    const res = await api("/api/library?" + params);
    render($("#library-grid"), res.items);
    msg.className = "msg";
    msg.textContent = `${res.items.length} รายการ`;
  } catch (e) {
    msg.className = "msg error";
    msg.textContent = e.message;
  }
}

function show(view) {
  document.querySelectorAll(".tab").forEach((t) => t.classList.toggle("active", t.dataset.view === view));
  $("#search-view").hidden = view !== "search";
  $("#library-view").hidden = view !== "library";
}

async function poll() {
  for (const [id, card] of [...polling]) {
    polling.delete(id);
    try { setBadge(card, await api(`/api/saves/${id}`)); } catch { /* retry next tick */ polling.set(id, card); }
  }
}

async function init() {
  document.querySelectorAll(".tab").forEach((t) => (t.onclick = () => { show(t.dataset.view); if (t.dataset.view === "library") loadLibrary(); }));
  $("#search-form").onsubmit = doSearch;
  $("#library-form").onsubmit = loadLibrary;
  const cfg = await api("/api/config");
  for (const p of cfg.platforms.sort()) $("#platform").append(new Option(p, p));
  $("#footer").textContent = `ไฟล์จะถูกบันทึกที่ ${cfg.download_dir}`;
  setInterval(poll, 2000);
}

init();
