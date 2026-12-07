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

function renderCard(item, local) {
  const card = $("#card-tpl").content.firstElementChild.cloneNode(true);
  const a = card.querySelector(".thumb");
  const img = card.querySelector("img");
  img.onerror = () => img.remove(); // TikTok cover links expire after a while
  if (local && item.save && item.save.status === "done") {
    // library: preview and open the downloaded file instead of the original post
    const src = `/api/saves/${item.save.id}/files/0`;
    if (item.media_type === "video") {
      const v = document.createElement("video");
      v.muted = true; v.preload = "metadata"; v.src = src + "#t=0.1";
      v.onerror = () => { if (item.thumb_url) { v.replaceWith(img); img.src = item.thumb_url; } };
      img.replaceWith(v);
    } else {
      img.src = src;
    }
    a.removeAttribute("target");
    a.href = "#";
    a.onclick = (e) => { e.preventDefault(); openViewer(item); };
  } else {
    a.href = item.url;
    if (item.thumb_url) img.src = item.thumb_url; else img.remove();
  }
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

function render(grid, items, local = false) {
  grid.replaceChildren(...items.map((it) => renderCard(it, local)));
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
  const show = () => {
    const f = files[i];
    let el;
    if (f.kind === "video") {
      el = document.createElement("video");
      el.controls = true; el.autoplay = true; el.playsInline = true;
    } else if (f.kind === "image") {
      el = document.createElement("img");
    } else {
      el = document.createElement("a");
      el.textContent = "เปิดไฟล์ " + f.name; el.target = "_blank";
      el.href = f.url;
    }
    if (el.tagName !== "A") el.src = f.url;
    stage.replaceChildren(el);
    info.textContent = (files.length > 1 ? `${i + 1}/${files.length} · ` : "") + f.name;
  };
  $("#viewer-prev").hidden = $("#viewer-next").hidden = files.length < 2;
  $("#viewer-prev").onclick = () => { i = (i - 1 + files.length) % files.length; show(); };
  $("#viewer-next").onclick = () => { i = (i + 1) % files.length; show(); };
  show();
}

function closeViewer() {
  $("#viewer").hidden = true;
  $("#viewer-stage").replaceChildren(); // stops playback
}

async function doSearch(ev) {
  ev && ev.preventDefault();
  const msg = $("#search-msg");
  const params = new URLSearchParams({ q: $("#q").value, platform: $("#platform").value, sort: $("#search-sort").value });
  if ($("#refresh").checked) params.set("refresh", "1");
  msg.className = "msg";
  msg.textContent = "กำลังค้นหา… (ครั้งแรกอาจใช้เวลา 1–3 นาที)";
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
  const params = new URLSearchParams({ platform: $("#library-platform").value, hashtag: $("#hashtag").value.replace(/^#/, ""), sort: $("#library-sort").value });
  try {
    const res = await api("/api/library?" + params);
    render($("#library-grid"), res.items, true);
    msg.className = "msg";
    msg.textContent = `ดาวน์โหลดแล้ว ${res.items.length} รายการ`;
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
  $("#viewer-close").onclick = closeViewer;
  $("#viewer").onclick = (e) => { if (e.target.id === "viewer") closeViewer(); };
  document.addEventListener("keydown", (e) => {
    if ($("#viewer").hidden) return;
    if (e.key === "Escape") closeViewer();
    if (e.key === "ArrowLeft") $("#viewer-prev").click();
    if (e.key === "ArrowRight") $("#viewer-next").click();
  });
  const cfg = await api("/api/config");
  for (const p of cfg.platforms.sort().reverse()) { // tiktok first
    $("#platform").append(new Option(p, p));
    $("#library-platform").append(new Option(p, p));
  }
  $("#footer").textContent = `ไฟล์จะถูกบันทึกที่ ${cfg.download_dir}`;
  setInterval(poll, 2000);
}

init();
