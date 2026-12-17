"use strict";

// ---------- helpers ----------
const $ = (s) => document.querySelector(s);
const el = (tag, props = {}, ...kids) => {
  const e = tag === "svg" ? document.createElementNS("http://www.w3.org/2000/svg", "svg") : document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (k === "class") e.className = v;
    else if (k === "dataset") Object.assign(e.dataset, v);
    else if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
    else if (k in e && !(e instanceof SVGElement)) e[k] = v;
    else e.setAttribute(k, v);
  }
  for (const c of kids.flat()) if (c != null) e.append(c instanceof Node ? c : String(c));
  return e;
};

async function api(method, path, body) {
  const r = await fetch("/api" + path, {
    method,
    headers: body ? { "Content-Type": "application/json" } : {},
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await r.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { /* not JSON */ }
  if (!r.ok) throw new Error((data && data.error) || text || r.statusText);
  return data;
}

function bytes(n) {
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return (i === 0 ? n.toFixed(0) : n.toFixed(n >= 100 ? 0 : 1)) + " " + u[i];
}
const rate = (n) => bytes(n || 0) + "/s";
function dur(ms) {
  const s = Math.max(0, Math.floor(ms / 1000));
  if (s < 60) return t("dur.s", { s });
  if (s < 3600) return t("dur.ms", { m: Math.floor(s / 60), s: s % 60 });
  return t("dur.hm", { h: Math.floor(s / 3600), m: Math.floor((s % 3600) / 60) });
}
// Go duration string ("1m30s", "500ms", "0s") → seconds
function parseGoDur(s) {
  if (!s) return 0;
  let total = 0;
  for (const [, n, u] of String(s).matchAll(/([\d.]+)(h|ms|m|s|us|µs|ns)/g)) {
    total += parseFloat(n) * ({ h: 3600, m: 60, s: 1, ms: 1e-3, us: 1e-6, "µs": 1e-6, ns: 1e-9 })[u];
  }
  return Math.round(total);
}

let toastTimer;
function toast(msg, err = false) {
  const box = $("#toast");
  box.textContent = msg;
  box.className = "toast" + (err ? " err" : "");
  box.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (box.hidden = true), err ? 6000 : 2200);
}

// ---------- state ----------
const S = {
  info: {},
  status: null,
  cfg: null,
  ifaces: [],
  history: {},        // link name → [rxRate…]
  totalHistory: [],
  prevConns: new Map(), // id → {rx, tx, t}
  rules: [],          // draft [{kind, value, action}]
  rulesDirty: false,
  builtin: true,
  settingsDirty: false,
};
const HISTORY = 600;
const cssVar = (n) => getComputedStyle(document.documentElement).getPropertyValue(n).trim();
const chartColor = (i) => cssVar("--chart-" + ((i % 6) + 1));

// ---------- navigation ----------
function show(page) {
  for (const p of document.querySelectorAll(".page")) p.hidden = p.id !== "page-" + page;
  for (const a of document.querySelectorAll(".nav")) a.classList.toggle("active", a.dataset.page === page);
  if (page === "conns") pollConns();
  if (page === "rules" && !S.rulesDirty) loadRulesDraft();
  if (page === "settings" && !S.settingsDirty) fillSettings();
  if (page === "home") renderAccel();
  if (page === "steam") renderSteam();
  if (page === "advanced") { renderHome(); drawChart(); }
  if (page === "doctor") loadClash();
}
const currentPage = () => (location.hash || "#home").slice(1);
window.addEventListener("hashchange", () => show(currentPage()));

// ---------- loading ----------
async function loadConfig() {
  S.cfg = await api("GET", "/v1/config");
  S.cfg.rules = S.cfg.rules || [];
  S.cfg.interfaces = S.cfg.interfaces || [];
  S.cfg.weights = S.cfg.weights || {};
  $("#s-path").textContent = (S.status && S.status.configPath) || "";
  fillWcm();
}
async function loadIfaces() {
  try { S.ifaces = await api("GET", "/v1/interfaces"); } catch { /* keep the last list */ }
}

async function saveConfig(next, okMsg = t("common.saved")) {
  try {
    await api("PUT", "/v1/config", next);
    S.cfg = next;
    toast(okMsg);
    return true;
  } catch (e) {
    toast(t("common.saveFailed", { msg: e.message }), true);
    return false;
  }
}
const cloneCfg = () => JSON.parse(JSON.stringify(S.cfg));

// ---------- what this computer can do ----------
// The system proxy and the virtual network interface need rights the
// window may not have: say so up front instead of failing on click.
function caps() {
  const os = S.info.os, mode = S.info.mode;
  const pkg = os === "windows" ? t("caps.pkgWin") : t("caps.pkgMac");
  const c = { sysproxy: "", tun: "", sysproxyReq: t("common.none"), tunReq: "" };
  if (os === "darwin") {
    c.sysproxyReq = t("caps.mac.sysproxyReq");
    c.tunReq = t("caps.mac.tunReq");
    if (mode === "builtin") {
      c.sysproxy = t("caps.mac.needService", { pkg });
      c.tun = c.sysproxy;
    }
  } else if (os === "windows") {
    c.sysproxyReq = t("caps.win.sysproxyReq");
    c.tunReq = t("caps.win.tunReq");
    if (mode === "service") c.sysproxy = t("caps.win.serviceNoProxy");
    if (mode === "builtin") c.tun = t("caps.win.needAdmin", { pkg });
  }
  return c;
}

function fillGuide() {
  const c = caps();
  $("#g-sysproxy").textContent = c.sysproxyReq;
  $("#g-tun").textContent = c.tunReq;
  $("#g-uninstall").textContent = S.info.os === "windows"
    ? t("guide.uninstallWin")
    : t("guide.uninstallMac");
}

async function copyText(text) {
  try { await navigator.clipboard.writeText(text); }
  catch {
    const ta = el("textarea", { value: text });
    document.body.append(ta); ta.select(); document.execCommand("copy"); ta.remove();
  }
  toast(t("common.copiedText", { text }));
}

// ---------- 加速（首页） / Boost (home) ----------
const KIND_ICON = { wifi: "i-wifi", wired: "i-wired", phone: "i-phone", other: "i-net" };
const labelOf = (name) => (S.ifaces.find((i) => i.name === name) || {}).label || name;

// Every network the computer has, in plain terms.
function netList() {
  const st = S.status;
  if (!st) return [];
  const byName = Object.fromEntries(st.links.map((l) => [l.Name, l]));
  const chosen = S.cfg && S.cfg.interfaces.length ? new Set(S.cfg.interfaces) : null;
  const names = [...new Set([...S.ifaces.map((i) => i.name), ...st.links.map((l) => l.Name)])];
  return names.map((name) => {
    const i = S.ifaces.find((x) => x.name === name) || {};
    const l = byName[name];
    const ck = (st.checks || {})[name] || {};
    return { name, label: i.label || name, kind: i.kind || "other", ip: i.ipv4 || i.ipv6 || "",
      exitIp: ck.exitIp || "", captive: !!ck.captive,
      used: !chosen || chosen.has(name), healthy: !!(l && l.Healthy) && !ck.captive, rx: l ? l.RxRate : 0,
      bytes: l ? l.RxBytes + l.TxBytes : 0, active: l ? l.Active : 0,
      weight: (S.cfg && S.cfg.weights && S.cfg.weights[name]) || 1 };
  });
}
const goodNets = () => netList().filter((n) => n.used && n.healthy);

// Groups of working networks that leave through the same public address:
// one broadband line behind them, so they do not add up.
function sameLines(nets) {
  const by = {};
  for (const n of nets) if (n.exitIp) (by[n.exitIp] = by[n.exitIp] || []).push(n);
  return Object.values(by).filter((g) => g.length > 1);
}
const loginURL = () => (S.info.os === "windows" ? "http://www.msftconnecttest.com/redirect" : "http://captive.apple.com/");
const openLogin = () => fetch("/app/open?url=" + encodeURIComponent(loginURL()), { method: "POST" });

async function keepNetworks(on) {
  try {
    S.status = await api("POST", "/v1/keep-networks", { enabled: on });
    toast(t(on ? "wcm.done" : "wcm.undone"));
  } catch (e) {
    toast(t("wcm.failed", { msg: e.message }), true);
  }
  renderAccel();
  fillWcm();
}

// Windows only: the switch in Settings.
function fillWcm() {
  const st = S.status;
  const row = $("#s-wcm-card");
  if (!row) return;
  row.hidden = !(st && st.wcm);
  if (st && st.wcm) {
    $("#s-wcm").checked = !st.wcm.minimize;
    $("#s-wcm").disabled = !st.wcm.canChange && !st.wcm.changed;
  }
}

// What a second network could be, given the one there is.
function addNetIdeas(kind) {
  const phone = t("idea.phone");
  if (kind === "wifi") return [t("idea.cableUsb"), phone];
  if (kind === "phone") return [t("idea.wifi"), t("idea.cable")];
  return [t("idea.wifi"), phone];
}

let accelBusy = false;
function accelState() {
  const st = S.status;
  if (!st) return "offline";
  if (accelBusy) return "busy";
  if (st.tun) return "on";
  if (caps().tun) return "locked";
  return "ready";
}

async function setAccel(on) {
  if (accelBusy) return;
  accelBusy = true;
  renderAccel(); renderSteam();
  try {
    if (on && !S.status.running) await api("POST", "/v1/start");
    await api("POST", "/v1/tun", { enabled: on });
    toast(on ? t("accel.started") : t("accel.stopped"));
  } catch (e) {
    toast(t(on ? "accel.startFailed" : "accel.stopFailed", { msg: e.message }), true);
  } finally {
    accelBusy = false;
    await tick();
  }
}

function accelClick() {
  const s = accelState();
  if (s === "on") setAccel(false);
  else if (s === "ready") setAccel(true);
  else if (s === "locked") location.hash = "#steam";
}

function installText() {
  return S.info.os === "windows"
    ? t("install.win")
    : t("install.mac");
}

function renderAccel() {
  const s = accelState();
  const nets = goodNets();
  const total = nets.reduce((a, n) => a + n.rx, 0);
  $("#accel-btn").className = "accel-btn " + s;
  $("#accel-label").textContent = t("accel.btn." + s);
  const T = {
    offline: [t("accel.offline"), t("accel.offlineSub")],
    on: [t("accel.on", { n: nets.length }), [t("accel.onSub1"), el("b", {}, rate(total)), t("accel.onSub2")]],
    busy: [t("accel.busy"), t("accel.busySub")],
    locked: [t("accel.locked"), t("accel.lockedSub") + installText()],
    ready: [t("accel.ready"), t("accel.readySub")],
  }[s];
  $("#accel-title").textContent = T[0];
  $("#accel-sub").replaceChildren(...[].concat(T[1]));
  renderNets(s);
  renderTip(nets);
}

function renderNets(state) {
  const all = netList();
  const good = all.filter((n) => n.used && n.healthy).length;
  $("#nets-sum").textContent = all.length ? t("nets.good", { n: good }) : "";
  const same = {};
  for (const g of sameLines(all.filter((n) => n.used && n.healthy))) {
    for (const n of g) same[n.name] = g.filter((x) => x !== n).map((x) => x.label).join("、");
  }
  const cards = all.map((n) => {
    const cls = !n.used ? "off" : n.healthy ? "" : "bad";
    const status = !n.used ? el("span", {}, t("net.unused"))
      : n.captive ? el("span", { class: "bad-text" }, t("net.captive"), " ",
        el("a", { href: "#", onclick: (e) => { e.preventDefault(); openLogin(); } }, t("net.captiveOpen")))
      : n.healthy ? el("span", { class: "ok-text" }, same[n.name] ? t("net.same", { other: same[n.name] }) : t("net.ok"))
      : el("span", { class: "bad-text" }, t("net.bad"));
    return el("div", { class: "net " + cls },
      el("span", { class: "net-ic" }, el("svg", {}, svgUse(KIND_ICON[n.kind] || "i-net"))),
      el("div", { class: "net-body" },
        el("div", { class: "net-name", title: n.name }, n.label),
        el("div", { class: "net-meta" }, status, n.ip ? " · " + n.ip : ""),
        n.kind === "phone" && n.used ? phoneUsage(n) : null),
      n.used && n.healthy && state === "on" ? el("span", { class: "net-speed" }, rate(n.rx)) : null);
  });
  for (const a of (S.status && S.status.inactive) || []) {
    if (all.some((n) => n.name === a.name)) continue;
    cards.push(el("div", { class: "net off" },
      el("span", { class: "net-ic" }, el("svg", {}, svgUse(KIND_ICON[a.kind] || "i-net"))),
      el("div", { class: "net-body" },
        el("div", { class: "net-name", title: a.name }, a.label),
        el("div", { class: "net-meta" }, el("span", { class: "bad-text" }, t("inactive." + a.reason)),
          " · ", t("inactive." + a.reason + "Fix." + (S.info.os === "windows" ? "win" : "mac"))))));
  }
  if (good < 2) {
    cards.push(el("div", { class: "net net-add" },
      el("span", { class: "net-ic" }, "+"),
      el("div", { class: "net-body" }, el("div", { class: "net-name" }, t("net.add")), el("div", { class: "net-meta" }, t("net.addSub")))));
  }
  $("#nets").replaceChildren(...cards);
}

// ---------- 手机流量 ----------
// 上限（GB）存在本机；0 表示不提醒。用量是 LinkFusion 这次启动以来经过这条网络的流量。
const phoneLimit = () => parseFloat(localStorage.getItem("lf-phone-limit-gb") || "0") || 0;
function phoneUsage(n) {
  const lim = phoneLimit();
  const over = lim > 0 && n.bytes >= lim * 1024 ** 3;
  const set = el("a", { href: "#", onclick: (e) => {
    e.preventDefault();
    const v = prompt(t("phone.prompt"), lim || 2);
    if (v === null) return;
    const g = parseFloat(v);
    if (!(g >= 0)) { toast(t("phone.notNumber"), true); return; }
    localStorage.setItem("lf-phone-limit-gb", String(g));
    renderAccel();
  } }, lim ? t("phone.limit", { n: lim }) : t("phone.setLimit"));
  return el("div", { class: "net-meta" + (over ? " bad-text" : "") },
    el("span", { title: t("phone.usedTitle") }, t("phone.used", { n: bytes(n.bytes) })), n.weight < 1 ? t("phone.less") : "", " · ", set);
}
function phoneOver(nets) {
  const lim = phoneLimit();
  return lim > 0 ? nets.find((n) => n.kind === "phone" && n.bytes >= lim * 1024 ** 3 && n.weight >= 1) : null;
}

function renderTip(nets) {
  const tip = $("#tip");
  if (!S.status) { tip.hidden = true; return; }
  tip.hidden = false;
  const over = phoneOver(nets);
  const single = accelState() === "on" && nets.length >= 2 &&
    nets.reduce((a, n) => a + n.active, 0) === 1 && nets.reduce((a, n) => a + n.rx, 0) > 200 * 1024;
  const st = S.status;
  const captive = netList().find((n) => n.used && n.captive);
  if (captive) {
    tip.className = "tip";
    tip.replaceChildren(el("div", {},
      el("h4", {}, t("tip.captive", { name: captive.label })),
      el("p", {}, t("tip.captiveText")),
      el("div", { class: "actions left" },
        el("button", { class: "btn primary", onclick: openLogin }, t("net.captiveOpen")))));
    return;
  }
  if (over) {
    tip.className = "tip";
    tip.replaceChildren(el("div", {},
      el("h4", {}, t("tip.over", { used: bytes(over.bytes), limit: phoneLimit() })),
      el("p", {}, t("tip.overText")),
      el("div", { class: "actions left" },
        el("button", { class: "btn primary", onclick: () => setWeight(over.name, 0.2) }, t("tip.overLess")),
        el("button", { class: "btn", onclick: () => toggleIface(over.name, false) }, t("tip.overOff")))));
    return;
  }
  if (st.wcm && st.wcm.minimize && st.wcm.relevant) {
    tip.className = "tip";
    tip.replaceChildren(el("div", {},
      el("h4", {}, t("wcm.title")),
      el("p", {}, t(st.wcm.canChange ? "wcm.text" : "wcm.textNoAdmin")),
      st.wcm.canChange ? el("div", { class: "actions left" },
        el("button", { class: "btn primary", onclick: () => keepNetworks(true) }, t("wcm.allow"))) : ""));
    return;
  }
  const sameG = sameLines(nets)[0];
  if (sameG && sameG.length === nets.length) {
    tip.className = "tip";
    tip.replaceChildren(el("div", {},
      el("h4", {}, t("tip.same", { names: sameG.map((n) => n.label).join("、") })),
      el("p", {}, t("tip.sameText")),
      el("ul", {}, ...addNetIdeas(nets[0].kind).map((idea) => el("li", {}, idea)))));
    return;
  }
  if (single) {
    tip.className = "tip info";
    tip.replaceChildren(el("div", {},
      el("h4", {}, t("tip.single")),
      el("p", {}, t("tip.singleText"))));
    return;
  }
  if (nets.length === 0) {
    tip.className = "tip";
    tip.replaceChildren(el("div", {}, el("h4", {}, t("tip.none")), el("p", {}, t("tip.noneText"))));
  } else if (nets.length === 1) {
    tip.className = "tip";
    tip.replaceChildren(el("div", {},
      el("h4", {}, t("tip.one", { name: nets[0].label })),
      el("p", {}, t("tip.oneText")),
      el("ul", {}, ...addNetIdeas(nets[0].kind).map((idea) => el("li", {}, idea)))));
  } else {
    tip.className = "tip info";
    tip.replaceChildren(el("div", {},
      el("h4", {}, t("tip.tip")),
      el("p", {}, t("tip.tipText"))));
  }
}

// ---------- 加速下载 / Accelerated download ----------
let dlPoll = null;
async function loadDownloads() {
  let list = [];
  try { list = await (await fetch("/app/downloads")).json(); } catch { return; }
  renderDownloads(list);
  const running = list.some((j) => j.state === "running");
  if (running && !dlPoll) dlPoll = setInterval(loadDownloads, 1000);
  if (!running && dlPoll) { clearInterval(dlPoll); dlPoll = null; }
}
function renderDownloads(list) {
  const fileOf = (p) => p.split(/[\\/]/).pop();
  $("#dl-list").replaceChildren(...list.slice(0, 5).map((j) => {
    const g = j.progress || {};
    const p = { total: g.Total, done: g.Done, rate: g.Rate, split: g.Split };
    const pct = p.total > 0 ? Math.floor((p.done / p.total) * 100) : null;
    const per = (g.Paths || []).filter((x) => x.Bytes > 0).map((x) => labelOf(x.Name) + " " + rate(x.Rate)).join(" + ");
    let line;
    if (j.state === "running") {
      line = [t("dl.running", { pct: pct == null ? "…" : pct + "%", rate: rate(p.rate || 0) }), per ? " · " + per : "",
        p.total > 0 && p.split === false ? " · " + t("dl.noSplit") : ""];
    } else if (j.state === "done") {
      const secs = (new Date(j.ended) - new Date(j.started)) / 1000;
      line = [el("span", { class: "ok-text" }, t("dl.done", { size: bytes(p.done || 0), rate: rate(secs > 0 ? (p.done || 0) / secs : 0) })), " ",
        el("a", { href: "#", onclick: (e) => { e.preventDefault(); fetch("/app/download/reveal?id=" + j.id, { method: "POST" }); } }, t("dl.reveal"))];
    } else {
      line = [el("span", { class: "bad-text" }, j.state === "cancelled" ? t("dl.cancelled") : t("dl.failed", { msg: j.error || "" }))];
    }
    return el("span", { class: "dl-item" },
      el("b", { title: j.url }, fileOf(j.file)), " ", ...line,
      j.state === "running" ? el("a", { href: "#", class: "dl-cancel", onclick: (e) => {
        e.preventDefault(); fetch("/app/download/cancel?id=" + j.id, { method: "POST" }).then(loadDownloads);
      } }, t("dl.cancel")) : null);
  }));
}
$("#dl-btn").addEventListener("click", async () => {
  const btn = $("#dl-btn");
  const u = $("#dl-url").value.trim();
  if (!u) { toast(t("dl.empty"), true); return; }
  if (btn.disabled) return; // a double click must not start it twice
  btn.disabled = true;
  let r, d;
  try {
    r = await fetch("/app/download", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ url: u }) });
    d = await r.json().catch(() => ({}));
  } catch (e) {
    toast(t("dl.startFailed", { msg: String(e) }), true); return;
  } finally {
    btn.disabled = false;
  }
  if (!r.ok) { toast(t("dl.startFailed", { msg: d.error || r.statusText }), true); return; }
  $("#dl-url").value = "";
  toast(t("dl.started"));
  loadDownloads();
});
$("#dl-url").addEventListener("keydown", (e) => { if (e.key === "Enter") $("#dl-btn").click(); });

async function runSpeed(btn, out) {
  const old = btn.textContent;
  btn.disabled = true;
  btn.textContent = t("speed.testing");
  out.textContent = t("speed.running");
  try {
    const r = await fetch("/app/speedtest?lang=" + LANG, { method: "POST" });
    const d = await r.json();
    if (!r.ok) throw new Error(d.error || r.statusText);
    out.textContent = speedText(d);
  } catch (e) {
    out.textContent = t("speed.failed", { msg: e.message });
  } finally {
    btn.disabled = false;
    btn.textContent = old;
  }
}

// speedText explains a speed test result. Every number in it was measured:
// each network by itself, then all of them together through LinkFusion.
function speedText(d) {
  let s = t("speed.result", { rate: rate(d.rate) });
  const alone = (d.alone || []).filter((a) => a.rate > 0);
  if (alone.length > 1) {
    const best = alone.reduce((a, b) => (b.rate > a.rate ? b : a));
    const x = d.rate / best.rate;
    const v = { x: x.toFixed(1), name: labelOf(best.name), best: rate(best.rate) };
    s += x >= 1.15 ? t("speed.gain", v) : x >= 0.85 ? t("speed.noGain", v) : t("speed.worse", v);
    s += t("speed.alone", { parts: alone.map((a) => `${labelOf(a.name)} ${rate(a.rate)}`).join(" · ") });
  } else {
    const parts = (d.parts || []).filter((p) => p.rate > 20 * 1024).map((p) => `${labelOf(p.name)} ${rate(p.rate)}`);
    if (parts.length > 1) s += t("speed.parts", { parts: parts.join(" + ") });
    else if (parts.length === 1) s += t("speed.onlyOne", { part: parts[0] });
  }
  if (d.source) s += t("speed.source", { source: d.source });
  return s;
}

// ---------- 示例：Steam / Example: Steam ----------
function renderSteam() {
  if (!$("#w1")) return;
  const st = S.status, nets = goodNets(), c = caps(), s = accelState();
  const ok = [nets.length >= 2, !!st && !c.tun, s === "on"];
  const one = nets[0];
  $("#w1-status").replaceChildren(ok[0]
    ? el("span", { class: "ok-text" }, t("w1.ok", { n: nets.length, list: nets.map((n) => n.label).join(t("list.sep")) }))
    : el("div", {}, el("span", { class: "bad-text" }, nets.length ? t("w1.one", { name: one.label }) : t("w1.none")),
        one ? el("ul", {}, ...addNetIdeas(one.kind).map((idea) => el("li", {}, idea))) : null));
  const installed = st && (S.info.mode === "service" || !c.tun);
  $("#w2-text").textContent = installed ? t("w2.done") : installText();
  $("#w2-status").replaceChildren(installed ? el("span", { class: "ok-text" }, t("w2.ok")) : el("span", { class: "bad-text" }, t("w2.no")));
  $("#w3-status").replaceChildren(ok[2] ? el("span", { class: "ok-text" }, t("w3.ok")) : s === "busy" ? t("w3.busy") : "");
  const b3 = $("#w3-btn");
  b3.hidden = ok[2];
  b3.disabled = !ok[1] || s === "busy";
  // live bars
  const live = nets.map((n) => [n.label, n.rx]);
  const total = live.reduce((a, [, v]) => a + v, 0);
  const max = Math.max(total, 512 * 1024);
  const bar = (label, v, cls, color) => el("div", { class: "lbar " + (cls || "") },
    el("span", { class: "ebar-label" }, label),
    el("span", { class: "ebar-track" }, el("i", { style: `width:${Math.min(100, (v / max) * 100)}%;background:${color}` })),
    el("span", { class: "ebar-num" }, rate(v)));
  $("#live").replaceChildren(...live.map(([l, v], i) => bar(l, v, "", chartColor(i))),
    ...(live.length ? [bar(t("common.total"), total, "total", `linear-gradient(90deg, ${cssVar("--accent")}, ${cssVar("--accent-2")})`)] : []));
  const busy = live.filter(([, v]) => v > 100 * 1024).length;
  const done = [...ok, ok[0] && ok[1] && ok[2] && busy >= 2];
  const cur = done.indexOf(false);
  ["#w1", "#w2", "#w3", "#w4"].forEach((id, i) => {
    $(id).className = "walk-step " + (done[i] ? "done" : i === cur ? "current" : "todo");
  });
}

$("#accel-btn").addEventListener("click", accelClick);
$("#w3-btn").addEventListener("click", () => setAccel(true));
$("#speed-btn").addEventListener("click", () => runSpeed($("#speed-btn"), $("#speed-result")));
$("#w4-steam").addEventListener("click", () => fetch("/app/open-steam", { method: "POST" }));
$("#w4-speed").addEventListener("click", () => { runSpeed($("#w4-speed"), $("#w4-result")); });

// ---------- 线路与接入（高级） / Networks & access (advanced) ----------
function renderHome() {
  const st = S.status;
  const stateEl = $("#state");
  stateEl.className = "state";
  if (!st) {
    $("#state-text").textContent = t("adv.offline");
    stateEl.classList.add("err");
    return;
  }
  const healthy = st.links.filter((l) => l.Healthy).length;
  if (st.running) {
    stateEl.classList.add("on");
    $("#state-text").textContent = t("adv.running", { healthy, total: st.links.length }) +
      (st.tun ? t("adv.runningTun", { tun: st.tun }) : "");
  } else if (st.error) {
    stateEl.classList.add("err");
    $("#state-text").textContent = t("adv.startFailed", { msg: st.error });
  } else {
    $("#state-text").textContent = t("adv.stopped");
  }
  $("#toggle").textContent = st.running ? t("agg.stop") : t("agg.start");
  $("#toggle").classList.toggle("primary", !st.running);
  $("#hero-links").replaceChildren(t("adv.heroLinks1"), el("b", {}, `${healthy} / ${st.links.length}`), t("adv.heroLinks2"));
  const c = caps();
  const sp = $("#sysproxy");
  if (document.activeElement !== sp) sp.checked = st.systemProxy;
  sp.disabled = !st.running || (!!c.sysproxy && !st.systemProxy);
  const tm = $("#tunmode");
  if (document.activeElement !== tm && !tm.dataset.busy) tm.checked = !!st.tun;
  tm.disabled = !st.running || !!tm.dataset.busy || (!!c.tun && !st.tun);
  const note = (id, on, onText, need) => {
    const n = $(id);
    n.className = "mode-note" + (on ? " on" : need ? " warn" : "");
    n.textContent = on ? onText : need || (st.running ? "" : t("mode.needRunning"));
  };
  note("#mn-sysproxy", st.systemProxy, t("mode.sysproxyOn"), c.sysproxy);
  note("#mn-tun", !!st.tun, t("mode.tunOn", { tun: st.tun }), c.tun);
  $("#mc-sysproxy").classList.toggle("on", !!st.systemProxy);
  $("#mc-tun").classList.toggle("on", !!st.tun);

  $("#t-rx").textContent = st.running ? rate(st.rxRate) : "–";
  $("#t-tx").textContent = st.running ? rate(st.txRate) : "–";
  $("#t-conns").textContent = st.running ? st.conns : "–";
  $("#t-total").textContent = bytes(st.rxBytes);

  // banner
  const b = $("#banner");
  let msg = "";
  if (st.running && st.links.length === 0) msg = t("banner.noLinks");
  else if (st.running && healthy === 0) msg = t("banner.noneHealthy");
  else if (st.running && healthy === 1 && st.links.length > 1) msg = t("banner.oneHealthy");
  b.textContent = msg;
  b.hidden = !msg;

  // links
  const byName = Object.fromEntries(st.links.map((l) => [l.Name, l]));
  const names = [...new Set([...S.ifaces.map((i) => i.name), ...st.links.map((l) => l.Name)])];
  const chosen = S.cfg && S.cfg.interfaces.length ? new Set(S.cfg.interfaces) : null;
  const tbody = $("#links");
  const focused = document.activeElement && document.activeElement.dataset.weight;
  if (focused) return; // do not re-render under the cursor while typing a weight
  tbody.replaceChildren(...names.map((name) => {
    const l = byName[name];
    const iface = S.ifaces.find((i) => i.name === name) || {};
    const inUse = !chosen || chosen.has(name);
    let pill;
    if (!st.running) pill = el("span", { class: "pill off" }, t("pill.notRunning"));
    else if (!inUse) pill = el("span", { class: "pill off" }, t("pill.notUsed"));
    else if (!l) pill = el("span", { class: "pill off" }, t("pill.inactive"));
    else pill = l.Healthy ? el("span", { class: "pill ok" }, t("pill.ok")) : el("span", { class: "pill bad" }, t("pill.down"));
    const sw = el("input", { type: "checkbox", class: "switch", checked: inUse, onchange: (e) => toggleIface(name, e.target.checked, e.target) });
    const weight = el("input", {
      class: "input weight", type: "number", min: "0.1", step: "0.5",
      value: (S.cfg && S.cfg.weights[name]) || 1, dataset: { weight: name },
      onchange: (e) => setWeight(name, e.target.value),
    });
    return el("tr", {},
      el("td", {}, sw),
      el("td", {}, el("b", {}, name)),
      el("td", {}, pill),
      el("td", { class: "mono small" }, iface.ipv4 || iface.ipv6 || ""),
      el("td", { class: "num" }, l ? rate(l.RxRate) : ""),
      el("td", { class: "num" }, l ? rate(l.TxRate) : ""),
      el("td", { class: "num" }, l ? l.Active : ""),
      el("td", { class: "num" }, l && l.RTT ? Math.round(l.RTT / 1e6) + " ms" : ""),
      el("td", { class: "num" }, l && l.Capacity ? rate(l.Capacity) : ""),
      el("td", { class: "num" }, weight));
  }));
  renderPorts(st);
}

function renderPorts(st) {
  const key = (st.socks || "") + "|" + (st.http || "");
  const box = $("#ports");
  if (box.dataset.key === key) return;
  box.dataset.key = key;
  const row = (k, v) => el("div", { class: "port" }, el("span", { class: "k" }, k), el("span", { class: "v" }, v),
    el("button", { class: "icon-btn", title: t("common.copy"), onclick: () => copyText(v) }, el("svg", {}, svgUse("i-copy"))));
  box.replaceChildren(...[st.socks && row("SOCKS5", st.socks), st.http && row("HTTP", st.http)].filter(Boolean));
  if (!box.children.length) box.append(el("span", { class: "muted small" }, t("ports.none")));
}

function svgUse(id) {
  const u = document.createElementNS("http://www.w3.org/2000/svg", "use");
  u.setAttribute("href", "#" + id);
  return u;
}

async function toggleIface(name, on, input) {
  const all = S.ifaces.map((i) => i.name);
  let list = S.cfg.interfaces.length ? [...S.cfg.interfaces] : [...all];
  list = on ? [...new Set([...list, name])] : list.filter((n) => n !== name);
  if (list.length === 0) {
    if (input) input.checked = true;
    toast(t("iface.keepOne"), true);
    return;
  }
  const next = cloneCfg();
  next.interfaces = all.every((n) => list.includes(n)) ? [] : list;
  if (!(await saveConfig(next, t(on ? "iface.added" : "iface.removed", { name }))) && input) input.checked = !on;
}

async function setWeight(name, v) {
  const w = parseFloat(v);
  if (!(w > 0)) { toast(t("weight.invalid"), true); return; }
  const next = cloneCfg();
  if (w === 1) delete next.weights[name]; else next.weights[name] = w;
  await saveConfig(next, t("weight.set", { name, w }));
}

$("#toggle").addEventListener("click", async () => {
  const btn = $("#toggle");
  btn.disabled = true;
  try {
    S.status = await api("POST", S.status && S.status.running ? "/v1/stop" : "/v1/start");
    renderHome();
  } catch (e) {
    toast(e.message, true);
  } finally {
    btn.disabled = false;
  }
});

$("#tunmode").addEventListener("change", async (e) => {
  const on = e.target.checked;
  e.target.dataset.busy = "1";
  e.target.disabled = true;
  toast(on ? t("tun.turningOn") : t("tun.turningOff"));
  try {
    await api("POST", "/v1/tun", { enabled: on });
    await loadConfig();
    toast(on ? t("tun.on") : t("tun.off"));
  } catch (err) {
    e.target.checked = !on;
    toast(t("tun.error", { msg: err.message }), true);
  } finally {
    delete e.target.dataset.busy;
    e.target.disabled = false;
    e.target.blur();
  }
});

$("#sysproxy").addEventListener("change", async (e) => {
  const on = e.target.checked;
  try {
    await api("POST", "/v1/system-proxy", { enabled: on });
    await loadConfig();
    toast(on ? t("sysproxy.on") : t("sysproxy.off"));
  } catch (err) {
    e.target.checked = !on;
    toast(t("sysproxy.error", { msg: err.message }), true);
  }
});

// ---------- chart ----------
function pushHistory(st) {
  const names = st && st.running ? st.links.map((l) => l.Name) : [];
  for (const n of names) S.history[n] = S.history[n] || [];
  for (const n of Object.keys(S.history)) {
    const l = st && st.links.find((x) => x.Name === n);
    S.history[n].push(l ? l.RxRate : 0);
    if (S.history[n].length > HISTORY) S.history[n].shift();
  }
  S.totalHistory.push(st && st.running ? st.rxRate : 0);
  if (S.totalHistory.length > HISTORY) S.totalHistory.shift();
}

function drawChart() {
  const c = $("#chart");
  if (!c.offsetParent) return;
  const dpr = window.devicePixelRatio || 1;
  const w = c.clientWidth, h = c.clientHeight;
  c.width = w * dpr; c.height = h * dpr;
  const g = c.getContext("2d");
  g.scale(dpr, dpr);
  const line = cssVar("--line"), muted = cssVar("--muted"), text = cssVar("--text");
  const series = Object.entries(S.history);
  const max = niceMax(Math.max(1024, ...S.totalHistory, ...series.flatMap(([, v]) => v)) * 1.08);
  const left = 66, top = 8, bottom = 20, plotW = w - left - 4, plotH = h - top - bottom;
  g.font = "11px " + cssVar("--font");
  g.fillStyle = muted; g.strokeStyle = line; g.lineWidth = 1;
  for (let i = 0; i <= 3; i++) {
    const y = Math.round(top + plotH * (i / 3)) + .5;
    g.setLineDash(i === 3 ? [] : [3, 4]);
    g.beginPath(); g.moveTo(left, y); g.lineTo(w - 4, y); g.stroke();
    g.textAlign = "right"; g.textBaseline = "middle";
    g.fillText(rate(max * (1 - i / 3)), left - 10, y);
  }
  g.setLineDash([]);
  g.textAlign = "left"; g.textBaseline = "alphabetic";
  g.fillText(t("chart.ago"), left, h - 4);
  g.textAlign = "right"; g.fillText(t("chart.now"), w - 4, h - 4);
  const pts = (vals) => {
    const n = vals.length;
    return vals.map((v, i) => [left + plotW * ((HISTORY - n + i) / (HISTORY - 1)), top + plotH * (1 - v / max)]);
  };
  const path = (p) => { g.beginPath(); p.forEach(([x, y], i) => (i ? g.lineTo(x, y) : g.moveTo(x, y))); };
  series.forEach(([, v], i) => {
    if (!v.length) return;
    const p = pts(v), col = chartColor(i);
    path(p); g.lineTo(p[p.length - 1][0], top + plotH); g.lineTo(p[0][0], top + plotH); g.closePath();
    const grad = g.createLinearGradient(0, top, 0, top + plotH);
    grad.addColorStop(0, col + "33"); grad.addColorStop(1, col + "00");
    g.fillStyle = grad; g.fill();
    path(p); g.strokeStyle = col; g.lineWidth = 1.8; g.lineJoin = "round"; g.stroke();
  });
  if (series.length > 1 && S.totalHistory.length) {
    path(pts(S.totalHistory)); g.strokeStyle = text; g.globalAlpha = .55; g.lineWidth = 1.2; g.setLineDash([4, 3]); g.stroke();
    g.setLineDash([]); g.globalAlpha = 1;
  }
  $("#legend").replaceChildren(
    ...series.map(([n], i) => el("span", {}, el("i", { style: "background:" + chartColor(i) }), n)),
    ...(series.length > 1 ? [el("span", {}, el("i", { style: "background:" + text + ";opacity:.55" }), t("common.total"))] : []));
}
function niceMax(v) {
  const p = Math.pow(2, Math.ceil(Math.log2(v / 3)));
  return p * 3;
}
window.addEventListener("resize", drawChart);

// ---------- connections ----------
async function pollConns() {
  let list;
  try { list = await api("GET", "/v1/connections"); } catch { return; }
  const now = performance.now();
  const q = $("#conn-search").value.trim().toLowerCase();
  const link = $("#conn-link").value;
  const rows = [];
  const next = new Map();
  for (const c of list) {
    const p = S.prevConns.get(c.id);
    const dt = p ? (now - p.t) / 1000 : 0;
    c.rxRate = p && dt > 0 ? Math.max(0, (c.rx - p.rx) / dt) : 0;
    c.txRate = p && dt > 0 ? Math.max(0, (c.tx - p.tx) / dt) : 0;
    next.set(c.id, { rx: c.rx, tx: c.tx, t: now });
    if (link && c.link !== link) continue;
    if (q && !(c.process + " " + c.target).toLowerCase().includes(q)) continue;
    rows.push(c);
  }
  S.prevConns = next;
  rows.sort((a, b) => b.rxRate - a.rxRate || b.id - a.id);

  const links = [...new Set(list.map((c) => c.link))].sort();
  const sel = $("#conn-link");
  const have = [...sel.options].slice(1).map((o) => o.value);
  if (links.join() !== have.join()) {
    const v = sel.value;
    sel.replaceChildren(el("option", { value: "" }, t("conns.allLinks")), ...links.map((l) => el("option", { value: l }, l === "direct" ? t("action.direct") : l)));
    sel.value = links.includes(v) ? v : "";
  }
  $("#conn-count").textContent = t("conns.count", { n: list.length }) + (rows.length !== list.length ? t("conns.showing", { n: rows.length }) : "");
  const nowMs = Date.now();
  $("#conns").replaceChildren(...rows.slice(0, 500).map((c) => el("tr", {},
    el("td", { class: "trunc" }, c.process || t("conns.unknown"), c.network === "udp" ? el("span", { class: "pill", style: "margin-left:6px" }, "UDP") : null),
    el("td", { class: "trunc mono small", title: c.target }, c.target),
    el("td", {}, c.link === "direct" ? t("action.direct") : c.link),
    el("td", { class: "small muted" }, c.rule === "default" ? t("conns.ruleDefault") : c.rule),
    el("td", { class: "num" }, dur(nowMs - new Date(c.started).getTime())),
    el("td", { class: "num" }, rate(c.rxRate)),
    el("td", { class: "num" }, rate(c.txRate)),
    el("td", { class: "num" }, bytes(c.rx)))));
  $("#conns-empty").hidden = rows.length > 0;
}
$("#conn-search").addEventListener("input", pollConns);
$("#conn-link").addEventListener("change", pollConns);

// ---------- rules ----------
const KINDS = [
  ["process", t("kind.process")], ["domain", t("kind.domain")], ["domain-suffix", t("kind.domain-suffix")],
  ["domain-keyword", t("kind.domain-keyword")], ["ip-cidr", t("kind.ip-cidr")], ["port", t("kind.port")],
];
const PLACEHOLDER = {
  process: t("ph.process"), domain: t("ph.domain"), "domain-suffix": t("ph.domain-suffix"),
  "domain-keyword": t("ph.domain-keyword"), "ip-cidr": t("ph.ip-cidr"), port: t("ph.port"),
};

function loadRulesDraft() {
  if (!S.cfg) return;
  S.rules = S.cfg.rules.map((r) => {
    const i = r.match.indexOf(":");
    return { kind: r.match.slice(0, i), value: r.match.slice(i + 1), action: r.action };
  });
  S.builtin = S.cfg.builtinRules !== false;
  setRulesDirty(false);
  renderRules();
}
function setRulesDirty(d) {
  S.rulesDirty = d;
  $("#rules-save").disabled = !d;
}
function actionOptions(cur) {
  const opts = [["aggregate", t("action.aggregate")], ["direct", t("action.direct")], ["reject", t("action.reject")]];
  const names = S.ifaces.map((i) => i.name);
  if (cur && cur.startsWith("interface:") && !names.includes(cur.slice(10))) names.push(cur.slice(10));
  for (const n of names) opts.push(["interface:" + n, t("action.only", { name: n })]);
  return opts.map(([v, label]) => el("option", { value: v, selected: v === cur }, label));
}

let dragFrom = -1;
function renderRules(badIndex = -1) {
  $("#builtin").checked = S.builtin;
  const tbody = $("#rules");
  tbody.replaceChildren(...S.rules.map((r, i) => {
    const kind = el("select", { class: "input", onchange: (e) => { r.kind = e.target.value; setRulesDirty(true); renderRules(); } },
      KINDS.map(([v, label]) => el("option", { value: v, selected: v === r.kind }, label)));
    const value = el("input", { class: "input mono" + (i === badIndex ? " bad" : ""), value: r.value, placeholder: PLACEHOLDER[r.kind] || "",
      oninput: (e) => { r.value = e.target.value; setRulesDirty(true); } });
    const action = el("select", { class: "input", onchange: (e) => { r.action = e.target.value; setRulesDirty(true); } }, actionOptions(r.action));
    const move = (d) => () => {
      const j = i + d;
      if (j < 0 || j >= S.rules.length) return;
      [S.rules[i], S.rules[j]] = [S.rules[j], S.rules[i]];
      setRulesDirty(true); renderRules();
    };
    const tr = el("tr", { dataset: { i } },
      el("td", { class: "handle", title: t("rules.drag") }, "⋮⋮"),
      el("td", {}, kind), el("td", {}, value), el("td", {}, action),
      el("td", {},
        el("button", { class: "icon-btn", title: t("rules.up"), onclick: move(-1) }, "↑"),
        el("button", { class: "icon-btn", title: t("rules.down"), onclick: move(1) }, "↓"),
        el("button", { class: "icon-btn", title: t("rules.delete"), onclick: () => { S.rules.splice(i, 1); setRulesDirty(true); renderRules(); } }, "✕")));
    // drag to reorder, started from the handle only
    tr.firstChild.addEventListener("mousedown", () => (tr.draggable = true));
    tr.addEventListener("dragstart", (e) => { dragFrom = i; tr.classList.add("dragging"); e.dataTransfer.effectAllowed = "move"; e.dataTransfer.setData("text/plain", String(i)); });
    tr.addEventListener("dragend", () => { tr.draggable = false; tr.classList.remove("dragging"); });
    tr.addEventListener("dragover", (e) => { e.preventDefault(); tr.classList.add("drop-above"); });
    tr.addEventListener("dragleave", () => tr.classList.remove("drop-above"));
    tr.addEventListener("drop", (e) => {
      e.preventDefault();
      tr.classList.remove("drop-above");
      if (dragFrom < 0 || dragFrom === i) return;
      const [r0] = S.rules.splice(dragFrom, 1);
      S.rules.splice(dragFrom < i ? i - 1 : i, 0, r0);
      dragFrom = -1;
      setRulesDirty(true); renderRules();
    });
    return tr;
  }));
  $("#rules-empty").hidden = S.rules.length > 0;
}

$("#rule-add").addEventListener("click", () => {
  S.rules.push({ kind: "process", value: "", action: "direct" });
  setRulesDirty(true);
  renderRules();
  const inputs = document.querySelectorAll("#rules input");
  inputs[inputs.length - 1].focus();
});
$("#builtin").addEventListener("change", (e) => { S.builtin = e.target.checked; setRulesDirty(true); });

$("#rules-save").addEventListener("click", async () => {
  const empty = S.rules.findIndex((r) => !r.value.trim());
  if (empty >= 0) { renderRules(empty); toast(t("rules.emptyValue", { n: empty + 1 }), true); return; }
  const next = cloneCfg();
  next.rules = S.rules.map((r) => ({ match: r.kind + ":" + r.value.trim(), action: r.action }));
  next.builtinRules = S.builtin;
  try {
    await api("PUT", "/v1/config", next);
    S.cfg = next;
    setRulesDirty(false);
    renderRules();
    toast(t("rules.saved"));
  } catch (e) {
    const m = /rule (\d+)/.exec(e.message);
    renderRules(m ? Number(m[1]) - 1 : -1);
    toast(t("common.saveFailed", { msg: e.message }), true);
  }
});

$("#rules-io").addEventListener("click", () => {
  $("#io-text").value = JSON.stringify(S.rules.map((r) => ({ match: r.kind + ":" + r.value, action: r.action })), null, 2);
  $("#io-dialog").showModal();
});
$("#io-cancel").addEventListener("click", () => $("#io-dialog").close());
$("#io-import").addEventListener("click", () => {
  let list;
  try {
    list = JSON.parse($("#io-text").value);
    if (!Array.isArray(list)) throw new Error(t("io.notArray"));
    list = list.map((r, i) => {
      if (!r || typeof r.match !== "string" || typeof r.action !== "string" || !r.match.includes(":")) throw new Error(t("io.badItem", { n: i + 1 }));
      const j = r.match.indexOf(":");
      return { kind: r.match.slice(0, j), value: r.match.slice(j + 1), action: r.action };
    });
  } catch (e) {
    toast(t("io.failed", { msg: e.message }), true);
    return;
  }
  S.rules = list;
  setRulesDirty(true);
  renderRules();
  $("#io-dialog").close();
  toast(t("io.imported", { n: list.length }));
});

// ---------- settings ----------
function fillSettings() {
  const c = S.cfg;
  if (!c) return;
  $("#s-socks").value = c.socks || "";
  $("#s-http").value = c.http || "";
  $("#s-bypass").value = (c.proxyBypass || []).join("\n");
  $("#s-adaptive").checked = c.adaptive !== false;
  $("#s-sticky").value = parseGoDur(c.sticky);
  $("#s-dns").value = (c.dns && c.dns.mode) || "link";
  $("#s-doh").value = ((c.dns && c.dns.doh) || []).join("\n");
  $("#s-fallback").value = ((c.dns && c.dns.fallback) || []).join(", ");
  $("#s-log").value = c.logLevel || "";
  $("#s-path").textContent = (S.status && S.status.configPath) || "";
  S.settingsDirty = false;
  $("#settings-save").disabled = true;
}
for (const id of ["s-socks", "s-http", "s-bypass", "s-adaptive", "s-sticky", "s-dns", "s-doh", "s-fallback", "s-log"]) {
  const e = document.getElementById(id);
  e.addEventListener(e.tagName === "SELECT" || e.type === "checkbox" ? "change" : "input", () => {
    S.settingsDirty = true;
    $("#settings-save").disabled = false;
  });
}
$("#s-wcm").addEventListener("change", (e) => keepNetworks(e.target.checked));
// Language: "" follows the system; the choice is kept on this computer.
const langSel = $("#s-lang");
langSel.value = localStorage.getItem("lf-lang") || "";
langSel.addEventListener("change", () => {
  if (langSel.value) localStorage.setItem("lf-lang", langSel.value);
  else localStorage.removeItem("lf-lang");
  location.reload();
});
const lines = (s) => s.split(/[\n,]/).map((x) => x.trim()).filter(Boolean);
$("#settings-save").addEventListener("click", async () => {
  const next = cloneCfg();
  next.socks = $("#s-socks").value.trim();
  next.http = $("#s-http").value.trim();
  next.proxyBypass = lines($("#s-bypass").value);
  next.adaptive = $("#s-adaptive").checked;
  next.sticky = Math.max(0, parseInt($("#s-sticky").value || "0", 10)) + "s";
  next.dns = { mode: $("#s-dns").value, doh: lines($("#s-doh").value), fallback: lines($("#s-fallback").value) };
  next.logLevel = $("#s-log").value;
  if (!next.socks && !next.http) { toast(t("set.needPort"), true); return; }
  if (await saveConfig(next, t("set.saved"))) {
    S.settingsDirty = false;
    $("#settings-save").disabled = true;
  }
});

// ---------- 体检 / Network check ----------
// Code → translated text, or undefined for a code this version does not know.
const VERDICT = (v) => tOpt("verdict." + v);
const ISSUE = (code) => tOpt("issue." + code);
const BIND = (b) => tOpt("bind." + b);
const ms = (v) => (v == null ? "–" : Math.round(v) + " ms");

async function runDoctor() {
  const btn = $("#doc-run");
  const bind = $("#doc-bind").checked;
  btn.disabled = true;
  btn.textContent = t("doc.running");
  $("#doc-sub").textContent = bind ? t("doc.testingBind") : t("doc.testing");
  try {
    renderDoctor(await api("GET", "/v1/diagnose" + (bind ? "" : "?bind=0")));
  } catch (e) {
    toast(t("doc.failed", { msg: e.message }), true);
  } finally {
    btn.disabled = false;
    btn.textContent = t("doc.again");
    $("#doc-sub").textContent = t("doc.sub");
  }
}

function renderDoctor(r) {
  const v = $("#doc-verdict");
  v.hidden = false;
  v.className = "verdict " + r.verdict;
  v.textContent = (tOpt("doc.verdict." + r.verdict) || "") +
    t("doc.verdictMeta", { n: (r.links || []).length, s: (r.duration || 0).toFixed(1) });
  const tb = $("#doc-links");
  tb.replaceChildren();
  const issues = [];
  for (const l of r.links || []) {
    const dns = l.dnsOk ? ms(l.dnsTime) : el("span", { class: "tag bad" }, t("doc.dnsFailed"));
    const bind = el("span", { class: "tag " + ({ ok: "good", failed: "bad" }[l.bind] || ""), title: l.bindDetail || "" }, BIND(l.bind) || l.bind);
    tb.append(el("tr", {},
      el("td", {}, el("b", {}, l.name), el("div", { class: "muted small" }, l.ipv4 || l.ipv6 || "")),
      el("td", {}, el("span", { class: "tag " + l.verdict }, VERDICT(l.verdict) || l.verdict)),
      el("td", { class: "num" }, l.rttAvg ? ms(l.rttAvg) : "–"),
      el("td", { class: "num" }, (l.loss ?? 0).toFixed(0) + "%"),
      el("td", { class: "num" }, l.rttAvg ? ms(l.jitter) : "–"),
      el("td", {}, dns),
      el("td", { class: "mono small" }, l.gateway || "–"),
      el("td", { class: "mono small" }, l.exitIp || "–"),
      el("td", {}, bind, l.speed ? el("div", { class: "muted small" }, rate(l.speed)) : null),
    ));
    for (const i of l.issues || []) issues.push({ ...i, who: l.name });
  }
  for (const i of r.checks || []) issues.push(i);
  $("#doc-empty").hidden = (r.links || []).length > 0;
  const ul = $("#doc-issue-list");
  ul.replaceChildren(...issues.map((i) => el("li", { class: i.level },
    (i.who ? t("doc.who", { who: i.who }) : "") + (ISSUE(i.code) || i.code), i.detail ? el("span", { class: "muted" }, " — " + i.detail) : null)));
  $("#doc-issues").hidden = issues.length === 0;
}

async function makeReport() {
  const btn = $("#rep-make");
  btn.disabled = true;
  btn.textContent = t("doc.making");
  try {
    const r = await fetch("/app/report", { method: "POST" });
    const d = await r.json();
    if (!r.ok) throw new Error(d.error || r.statusText);
    $("#rep-path").textContent = t("doc.savedPath", { path: d.path });
    $("#rep-reveal").hidden = false;
    toast(t("doc.reportSaved"));
  } catch (e) {
    toast(t("doc.makeFailed", { msg: e.message }), true);
  } finally {
    btn.disabled = false;
    btn.textContent = t("doc.make");
  }
}

async function loadClash() {
  const box = $("#clash-text");
  try {
    const r = await fetch("/api/v1/clash");
    const text = await r.text();
    if (!r.ok) {
      let msg = text;
      try { msg = JSON.parse(text).error; } catch { /* plain */ }
      throw new Error(msg);
    }
    box.value = text;
  } catch (e) {
    box.value = "# " + t("doc.clashFailed", { msg: e.message });
  }
}

async function copyClash() {
  const box = $("#clash-text");
  try {
    await navigator.clipboard.writeText(box.value);
  } catch {
    box.select();
    document.execCommand("copy");
  }
  toast(t("common.copied"));
}

$("#doc-run").addEventListener("click", runDoctor);
$("#rep-make").addEventListener("click", makeReport);
$("#rep-reveal").addEventListener("click", () => fetch("/app/reveal", { method: "POST" }));
$("#clash-copy").addEventListener("click", copyClash);

// ---------- main loop ----------
async function tick() {
  try {
    S.status = await api("GET", "/v1/status");
  } catch {
    S.status = null;
  }
  pushHistory(S.status);
  const page = currentPage();
  if (page === "home") renderAccel();
  if (page === "steam") renderSteam();
  if (page === "advanced") { renderHome(); drawChart(); }
  if (page === "conns") pollConns();
}

async function init() {
  try {
    S.info = await (await fetch("/app/info")).json();
  } catch { S.info = {}; }
  const forced = new URLSearchParams(location.search).get("os"); // preview another platform's look
  if (forced) S.info.os = forced;
  document.documentElement.dataset.os = S.info.os || "";
  $("#mode").textContent = (S.info.mode && tOpt("mode." + S.info.mode)) || "";
  $("#mode").title = (S.info.mode && tOpt("mode." + S.info.mode + ".title")) || "";
  fillGuide();
  $("#ver").textContent = S.info.version ? t("ver", { v: S.info.version }) : "";
  try {
    await Promise.all([loadConfig(), loadIfaces()]);
  } catch (e) {
    toast(t("config.loadFailed", { msg: e.message }), true);
  }
  await tick();
  loadDownloads();
  show(currentPage());
  setInterval(tick, 1000);
  setInterval(loadIfaces, 5000);
  checkUpdate();
  setInterval(checkUpdate, 6 * 3600 * 1000);
}

// ---------- 新版本提醒 / Update notice ----------
async function checkUpdate() {
  const bar = $("#update-bar");
  let u;
  try {
    const r = await fetch("/app/update");
    if (!r.ok) return;
    u = await r.json();
  } catch { return; }
  if (!u.newer || localStorage.getItem("lf-skip-update") === u.latest) { bar.hidden = true; return; }
  const open = (url) => fetch("/app/open?url=" + encodeURIComponent(url), { method: "POST" });
  const actions = el("div", { class: "actions left" },
    u.download ? el("button", { class: "btn primary", onclick: () => open(u.download) }, t("update.download")) : null,
    u.page ? el("button", { class: "btn", onclick: () => open(u.page) }, t("update.page")) : null,
    el("button", { class: "btn ghost", onclick: () => { localStorage.setItem("lf-skip-update", u.latest); bar.hidden = true; } }, t("update.skip")));
  bar.replaceChildren(el("div", {},
    el("h4", {}, t("update.title", { latest: u.latest, current: u.current })),
    el("p", {}, t("update.text")), actions));
  bar.hidden = false;
}
init();
