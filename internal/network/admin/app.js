// The operator's page: the open games of every kind, and the chat logs this server keeps (docs/protocol.md, "For the operator"). Everything shown is set as text,
// never as HTML. The token stays in this browser and goes only to this server, in the Authorization header.
"use strict";

const T = {
  en: {},
  it: {
    chat: "Chat", games: "Partite", open_games: "Partite aperte", no_lobbies: "Nessuna partita pubblica aperta.",
    note: "Qui cambia solo la lista: una partita già in corso continua, e chi ha il codice può ancora entrare.",
    kept_off: "Tenuti fuori dalla lista", for_how_long: "Per quanto tempo", h1: "1 ora", d1: "1 giorno", d7: "7 giorni",
    d30: "30 giorni", cancel: "Annulla", unlist: "Togli dalla lista", block: "Blocca host", unblock: "Riammetti",
    unlist_text: "La partita sparisce dalla lista per 12 ore. Lo stesso host può aprirne altre.",
    block_text: "Tutte le partite di questo host spariscono dalla lista e non può metterne altre. Vale per il suo indirizzo e la sua chiave: chi usa la stessa connessione resta fuori anche lui.",
    in_lobby: "in attesa", playing: "in partita", players: "giocatori", password: "password", closed: "ingresso chiuso",
    ago: "aperta da", silent: "non risponde da", left: "ancora", one_game: "solo questa partita", whole_host: "host bloccato",
    gone: "Non c'è più.", code: "codice", zip: "Scarica tutto (.zip)", logout: "Esci", login_title: "Amministrazione",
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
  unlist: "Take off the list", block: "Block host", unblock: "Allow again",
  unlist_text: "The game leaves the list for 12 hours. The same host can open others.",
  block_text: "Every game of this host leaves the list and it cannot list more. It holds for its address and its key: anyone on the same connection is kept off too.",
  in_lobby: "in the lobby", playing: "playing", players: "players", password: "password", closed: "no joining now",
  ago: "open for", silent: "silent for", left: "for another", one_game: "this game only", whole_host: "host blocked",
  gone: "It is no longer there.", code: "code",
};
const t = (k) => T[lang][k] || EN[k] || k;
document.documentElement.lang = lang;
for (const e of document.querySelectorAll("[data-t]")) if (T[lang][e.dataset.t]) e.textContent = T[lang][e.dataset.t];
for (const e of document.querySelectorAll("[data-tp]")) if (T[lang][e.dataset.tp]) e.placeholder = T[lang][e.dataset.tp];

const GAMES = { 1: "Ratchet & Clank", 2: "Going Commando", 3: "Up Your Arsenal", 4: "Deadlocked" };
const $ = (id) => document.getElementById(id);
const offset = -new Date().getTimezoneOffset();

let token = sessionStorage.getItem("rnn_admin") || localStorage.getItem("rnn_admin") || "";
let lobbies = [], blocks = [], tab = "lobbies", lobbyTimer = 0;
let chats = [], current = null, lines = [], seq = 0, timer = 0, listTimer = 0, busy = false;

function status(s) { $("status").textContent = s || ""; }

async function api(path, opts = {}) {
  const r = await fetch(path, { ...opts, headers: { Authorization: "Bearer " + token, ...(opts.body ? { "Content-Type": "application/json" } : {}) }, cache: "no-store" });
  if (r.status === 401 || r.status === 429) {
    const e = new Error(r.status === 401 ? t("wrong") : t("slow"));
    e.auth = true;
    throw e;
  }
  if (!r.ok) {
    const e = new Error(r.status + " " + r.statusText);
    e.gone = r.status === 404;
    throw e;
  }
  return r;
}

function showLogin(err) {
  clearInterval(timer), clearInterval(listTimer), clearInterval(lobbyTimer);
  if ($("ask").open) $("ask").close("no");
  $("app").hidden = $("lobbies").hidden = $("tabs").hidden = $("actions").hidden = true;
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
    await Promise.all([loadLobbies(), loadList()]);
  } catch (e) {
    sessionStorage.removeItem("rnn_admin"), localStorage.removeItem("rnn_admin");
    return showLogin(e.auth ? e.message : t("offline"));
  }
  $("login").hidden = true;
  $("tabs").hidden = $("actions").hidden = false;
  clearInterval(listTimer), clearInterval(lobbyTimer);
  lobbyTimer = setInterval(() => loadLobbies().catch(onError), 5000);
  listTimer = setInterval(() => loadList().catch(onError), 5000);
  const want = location.hash.slice(1);
  if (want && chats.some((c) => c.id === want)) {
    show("chats");
    open(want);
  } else show(want === "chats" ? "chats" : "lobbies");
}

function show(which) {
  tab = which;
  $("lobbies").hidden = which !== "lobbies";
  $("app").hidden = $("zip").hidden = which !== "chats";
  $("tab_lobbies").className = which === "lobbies" ? "on" : "";
  $("tab_chats").className = which === "chats" ? "on" : "";
}
$("tab_lobbies").addEventListener("click", () => {
  show("lobbies");
  history.replaceState(null, "", "#lobbies");
});
$("tab_chats").addEventListener("click", () => {
  show("chats");
  history.replaceState(null, "", "#" + (current || "chats"));
});

function span(seconds) {
  const m = Math.floor(seconds / 60), h = Math.floor(m / 60), d = Math.floor(h / 24);
  const g = lang === "it" ? "g" : "d";
  return d ? `${d} ${g} ${h % 24} h` : h ? `${h} h ${m % 60} min` : m ? `${m} min` : `${seconds} s`;
}

async function loadLobbies() {
  const j = await (await api("/v1/admin/lobbies")).json();
  lobbies = j.lobbies, blocks = j.blocks;
  status("");
  drawLobbies();
}

function card(title, parts, buttons) {
  const li = document.createElement("li");
  const text = document.createElement("div");
  const top = document.createElement("div");
  top.className = "t";
  top.append(...title);
  text.append(top);
  for (const p of parts) {
    const sub = document.createElement("div");
    sub.className = "s";
    sub.textContent = p.filter(Boolean).join(" · ");
    text.append(sub);
  }
  const row = document.createElement("div");
  row.className = "row";
  for (const [label, cls, run] of buttons) {
    const b = document.createElement("button");
    b.textContent = label;
    b.className = cls;
    b.addEventListener("click", run);
    row.append(b);
  }
  li.append(text, row);
  return li;
}

function drawLobbies() {
  $("count").textContent = lobbies.length || "";
  $("no_lobbies").hidden = lobbies.length > 0;
  $("lobby_list").replaceChildren(...lobbies.map((l) => {
    const badge = document.createElement("span");
    badge.className = "badge " + (l.state === "playing" ? "live" : "");
    badge.textContent = t(l.state === "playing" ? "playing" : "in_lobby");
    return card([l.name, badge], [
      [gameName(l.game_id), l.mode, l.map, `${l.players}/${l.max_players} ${t("players")}`, l.password && t("password"),
        l.state === "playing" && !l.drop_in && t("closed")],
      [`${t("ago")} ${span(l.age_s)}`, l.seen_s > 20 && `${t("silent")} ${l.seen_s} s`, l.build, `sim ${l.sim.slice(0, 8)}`,
        l.join.code ? `${t("code")} ${l.join.code}` : l.join.address],
    ], [
      [t("unlist"), "", () => act(l, false)],
      [t("block"), "danger", () => act(l, true)],
    ]);
  }));
  $("blocks").hidden = blocks.length === 0;
  $("block_list").replaceChildren(...blocks.map((b) => card([b.name], [
    [gameName(b.game_id), t(b.host ? "whole_host" : "one_game"), `${t("left")} ${span(b.left_s)}`],
  ], [[t("unblock"), "", () => change(`/v1/admin/blocks/${b.id}`, { method: "DELETE" })]])));
}

// act asks first, then takes one game off the list or blocks its host.
function act(l, host) {
  const d = $("ask");
  $("ask_title").textContent = `${t(host ? "block" : "unlist")}: ${l.name}`;
  $("ask_text").textContent = t(host ? "block_text" : "unlist_text");
  $("ask_time").hidden = !host;
  $("ask_yes").textContent = t(host ? "block" : "unlist");
  d.returnValue = "no";
  d.onclose = () => {
    if (d.returnValue !== "yes") return;
    if (host) change("/v1/admin/blocks", { method: "POST", body: JSON.stringify({ lobby: l.id, minutes: Number($("minutes").value) }) });
    else change(`/v1/admin/lobbies/${l.id}`, { method: "DELETE" });
  };
  d.showModal();
}

async function change(path, opts) {
  try {
    let gone = false;
    await api(path, opts).catch((e) => {
      if (!e.gone) throw e;
      gone = true;
    });
    await loadLobbies();
    if (gone) status(t("gone"));
  } catch (e) {
    onError(e);
  }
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
