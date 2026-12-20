// The operator's chat page: the logs this server keeps (docs/protocol.md, "Chat logs"). Everything shown is set as text,
// never as HTML. The token stays in this browser and goes only to this server, in the Authorization header.
"use strict";

const T = {
  en: {},
  it: {
    chat: "chat", zip: "Scarica tutto (.zip)", logout: "Esci", login_title: "Chat salvate",
    login_text: "Inserisci il token di amministrazione di questo server (RNN_ADMIN_TOKEN).",
    remember: "Ricorda su questo browser", enter: "Entra", filter_chats: "Filtra partite", no_chats: "Ancora nessuna chat salvata.",
    pick: "Scegli una partita a sinistra.", filter_lines: "Cerca", copy: "Copia", remove: "Elimina",
    follow: "Nuove righe ↓", wrong: "Token sbagliato.", slow: "Troppi tentativi: riprova tra un minuto.",
    offline: "Server non raggiungibile, riprovo…", lines: "righe", live: "in corso", ended: "finita",
    confirm: "Eliminare questa chat dal server? Non si può annullare.", copied: "Copiata.", game: "gioco",
  },
};
const lang = (navigator.language || "en").slice(0, 2) in T ? (navigator.language || "en").slice(0, 2) : "en";
const EN = {
  wrong: "Wrong token.", slow: "Too many tries: wait a minute.", offline: "The server does not answer, trying again…",
  lines: "lines", live: "live", ended: "ended", confirm: "Delete this chat from the server? This cannot be undone.",
  copied: "Copied.", game: "game",
};
const t = (k) => T[lang][k] || EN[k] || k;
document.documentElement.lang = lang;
for (const e of document.querySelectorAll("[data-t]")) if (T[lang][e.dataset.t]) e.textContent = T[lang][e.dataset.t];
for (const e of document.querySelectorAll("[data-tp]")) if (T[lang][e.dataset.tp]) e.placeholder = T[lang][e.dataset.tp];

const GAMES = { 1: "Ratchet & Clank", 2: "Going Commando", 3: "Up Your Arsenal", 4: "Deadlocked" };
const $ = (id) => document.getElementById(id);
const offset = -new Date().getTimezoneOffset();

let token = sessionStorage.getItem("rnn_admin") || localStorage.getItem("rnn_admin") || "";
let chats = [], current = null, lines = [], seq = 0, timer = 0, listTimer = 0, busy = false;

function status(s) { $("status").textContent = s || ""; }

async function api(path, opts = {}) {
  const r = await fetch(path, { ...opts, headers: { Authorization: "Bearer " + token }, cache: "no-store" });
  if (r.status === 401 || r.status === 429) {
    const e = new Error(r.status === 401 ? t("wrong") : t("slow"));
    e.auth = true;
    throw e;
  }
  if (!r.ok) throw new Error(r.status + " " + r.statusText);
  return r;
}

function showLogin(err) {
  clearInterval(timer), clearInterval(listTimer);
  $("app").hidden = $("actions").hidden = true;
  $("login").hidden = false;
  $("login_error").textContent = err || "";
  $("token").focus();
}

$("login").addEventListener("submit", async (e) => {
  e.preventDefault();
  token = $("token").value.trim();
  (($("remember").checked) ? localStorage : sessionStorage).setItem("rnn_admin", token);
  start();
});

$("logout").addEventListener("click", () => {
  sessionStorage.removeItem("rnn_admin"), localStorage.removeItem("rnn_admin");
  token = "", current = null;
  showLogin();
});

async function start() {
  try {
    await loadList();
  } catch (e) {
    sessionStorage.removeItem("rnn_admin"), localStorage.removeItem("rnn_admin");
    return showLogin(e.auth ? e.message : t("offline"));
  }
  $("login").hidden = true;
  $("app").hidden = $("actions").hidden = false;
  clearInterval(listTimer);
  listTimer = setInterval(() => loadList().catch(onError), 5000);
  const want = location.hash.slice(1);
  if (want && chats.some((c) => c.id === want)) open(want);
}

function onError(e) {
  if (e.auth) return showLogin(e.message);
  status(t("offline"));
}

const fmtDate = (s) => new Date(s).toLocaleString(lang, { dateStyle: "medium", timeStyle: "short" });
const fmtTime = (s) => new Date(s).toLocaleTimeString(lang, { hour: "2-digit", minute: "2-digit", second: "2-digit" });
const gameName = (id) => GAMES[id] || t("game") + " " + id;

async function loadList() {
  const r = await api("/v1/admin/chats");
  chats = (await r.json()).chats || [];
  status("");
  drawList();
}

function drawList() {
  const f = $("filter_chats").value.trim().toLowerCase();
  const ul = $("chats");
  ul.replaceChildren();
  for (const c of chats) {
    const words = [c.title, gameName(c.game_id), c.mode, c.build].join(" ").toLowerCase();
    if (f && !words.includes(f)) continue;
    const li = document.createElement("li");
    li.className = c.id === current ? "on" : "";
    const top = document.createElement("div");
    top.className = "t";
    if (c.open) {
      const d = document.createElement("span");
      d.className = "dot";
      d.title = t("live");
      top.append(d);
    }
    top.append(c.title || "—");
    const sub = document.createElement("div");
    sub.className = "s";
    sub.textContent = `${gameName(c.game_id)} · ${fmtDate(c.started)} · ${c.lines} ${t("lines")}`;
    li.append(top, sub);
    li.addEventListener("click", () => open(c.id));
    ul.append(li);
  }
  $("no_chats").hidden = chats.length > 0;
  if (current) {
    const c = chats.find((x) => x.id === current);
    if (c) drawHead(c);
  }
}
$("filter_chats").addEventListener("input", drawList);

function drawHead(c) {
  $("title").textContent = c.title || "—";
  const bits = [gameName(c.game_id), c.mode, c.build, fmtDate(c.started), `${c.lines} ${t("lines")}`, c.open ? t("live") : t("ended")];
  $("meta").textContent = bits.filter(Boolean).join(" · ");
}

function open(id) {
  current = id, lines = [], seq = 0;
  history.replaceState(null, "", "#" + id);
  $("pick").hidden = true;
  $("chat").hidden = false;
  $("lines").replaceChildren();
  $("filter_lines").value = "";
  drawList();
  clearInterval(timer);
  poll(true);
  timer = setInterval(() => poll(false), 2000);
}

async function poll(first) {
  if (busy || !current) return;
  busy = true;
  const id = current;
  try {
    const r = await api(`/v1/admin/chats/${id}?after=${seq}`);
    const j = await r.json();
    if (id !== current) return;
    drawHead(j.chat);
    if (j.lines.length) {
      const box = $("lines");
      const atEnd = first || box.scrollHeight - box.scrollTop - box.clientHeight < 40;
      lines.push(...j.lines);
      seq = j.lines[j.lines.length - 1].seq;
      drawLines(j.lines, false);
      if (atEnd) box.scrollTop = box.scrollHeight;
      else $("follow").hidden = false;
    }
    if (!j.chat.open) clearInterval(timer);
    status("");
  } catch (e) {
    onError(e);
  } finally {
    busy = false;
  }
}

const hue = (s) => [...s].reduce((h, c) => (h * 31 + c.charCodeAt(0)) >>> 0, 7) % 360;

function drawLines(add, again) {
  const box = $("lines");
  if (again) box.replaceChildren();
  const f = $("filter_lines").value.trim().toLowerCase();
  let day = again ? "" : box.dataset.day || "";
  for (const l of add) {
    if (f && !(l.text + " " + l.name).toLowerCase().includes(f)) continue;
    const d = new Date(l.at).toLocaleDateString(lang, { dateStyle: "full" });
    if (d !== day) {
      const li = document.createElement("li");
      li.className = "day";
      li.textContent = d;
      box.append(li);
      day = d;
    }
    const li = document.createElement("li");
    const time = document.createElement("time");
    time.dateTime = l.at;
    time.textContent = fmtTime(l.at);
    const body = document.createElement("div");
    const who = document.createElement("span");
    who.className = "who";
    who.style.color = `hsl(${hue(l.name || "-")} 70% 68%)`;
    who.textContent = l.name || "—";
    const txt = document.createElement("span");
    txt.className = "txt";
    if (f) mark(txt, l.text, f);
    else txt.textContent = l.text;
    body.append(who, txt);
    li.append(time, body);
    box.append(li);
  }
  box.dataset.day = day;
}

function mark(into, text, f) {
  const low = text.toLowerCase();
  let at = 0;
  for (let i = low.indexOf(f); i >= 0; i = low.indexOf(f, at)) {
    into.append(text.slice(at, i));
    const m = document.createElement("mark");
    m.textContent = text.slice(i, i + f.length);
    into.append(m);
    at = i + f.length;
  }
  into.append(text.slice(at));
}

$("filter_lines").addEventListener("input", () => drawLines(lines, true));
$("lines").addEventListener("scroll", () => {
  const b = $("lines");
  if (b.scrollHeight - b.scrollTop - b.clientHeight < 40) $("follow").hidden = true;
});
$("follow").addEventListener("click", () => {
  $("lines").scrollTop = $("lines").scrollHeight;
  $("follow").hidden = true;
});

async function download(path, fallback) {
  try {
    const r = await api(path);
    const m = /filename="([^"]+)"/.exec(r.headers.get("Content-Disposition") || "");
    const url = URL.createObjectURL(await r.blob());
    const a = document.createElement("a");
    a.href = url;
    a.download = m ? m[1] : fallback;
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 10000);
  } catch (e) {
    onError(e);
  }
}
$("txt").addEventListener("click", () => download(`/v1/admin/chats/${current}/file?format=txt&offset=${offset}`, "chat.txt"));
$("jsonl").addEventListener("click", () => download(`/v1/admin/chats/${current}/file?format=jsonl`, "chat.jsonl"));
$("zip").addEventListener("click", () => download(`/v1/admin/chats.zip?offset=${offset}`, "chat.zip"));
$("copy").addEventListener("click", async () => {
  const text = lines.map((l) => `[${fmtTime(l.at)}] ${l.name || "—"}: ${l.text}`).join("\n");
  await navigator.clipboard.writeText(text);
  status(t("copied"));
  setTimeout(() => status(""), 1500);
});
$("remove").addEventListener("click", async () => {
  if (!current || !confirm(t("confirm"))) return;
  try {
    await api(`/v1/admin/chats/${current}`, { method: "DELETE" });
    current = null;
    clearInterval(timer);
    history.replaceState(null, "", "#");
    $("chat").hidden = true;
    $("pick").hidden = false;
    await loadList();
  } catch (e) {
    onError(e);
  }
});

if (token) start();
else showLogin();
