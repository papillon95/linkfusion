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
  if (s < 60) return s + " 秒";
  if (s < 3600) return Math.floor(s / 60) + " 分 " + (s % 60) + " 秒";
  return Math.floor(s / 3600) + " 小时 " + Math.floor((s % 3600) / 60) + " 分";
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
  const t = $("#toast");
  t.textContent = msg;
  t.className = "toast" + (err ? " err" : "");
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (t.hidden = true), err ? 6000 : 2200);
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
}
async function loadIfaces() {
  try { S.ifaces = await api("GET", "/v1/interfaces"); } catch { /* keep the last list */ }
}

async function saveConfig(next, okMsg = "已保存") {
  try {
    await api("PUT", "/v1/config", next);
    S.cfg = next;
    toast(okMsg);
    return true;
  } catch (e) {
    toast("保存失败：" + e.message, true);
    return false;
  }
}
const cloneCfg = () => JSON.parse(JSON.stringify(S.cfg));

// ---------- what this computer can do ----------
// The system proxy and the virtual network interface need rights the
// window may not have: say so up front instead of failing on click.
function caps() {
  const os = S.info.os, mode = S.info.mode;
  const pkg = os === "windows" ? " LinkFusion-Setup.exe " : " LinkFusion 安装包（.pkg）";
  const c = { sysproxy: "", tun: "", sysproxyReq: "无", tunReq: "" };
  if (os === "darwin") {
    c.sysproxyReq = "Mac 上需要安装后台服务";
    c.tunReq = "需要安装后台服务";
    if (mode === "builtin") {
      c.sysproxy = `需要后台服务：退出本程序，双击${pkg}安装后即可使用`;
      c.tun = c.sysproxy;
    }
  } else if (os === "windows") {
    c.sysproxyReq = "无（以后台服务运行时不可用，请手动设置）";
    c.tunReq = "需要安装（LinkFusion-Setup.exe 会装好后台服务）";
    if (mode === "service") c.sysproxy = "后台服务改不到你的系统代理设置，请用虚拟网卡模式或手动设置";
    if (mode === "builtin") c.tun = `需要管理员权限：用${pkg}安装后可用`;
  }
  return c;
}

function fillGuide() {
  const c = caps();
  $("#g-sysproxy").textContent = c.sysproxyReq;
  $("#g-tun").textContent = c.tunReq;
  $("#g-uninstall").textContent = S.info.os === "windows"
    ? "在“设置 → 应用 → 已安装的应用”里找到 LinkFusion 点卸载。卸载会先还原系统代理、路由和 DNS，再删除程序、服务和设置。"
    : "在“终端”里运行 sudo linkfusion uninstall。卸载会先还原系统代理、路由和 DNS，再删除程序、后台服务和设置。没有安装、直接打开 app 使用的，退出后把 app 拖到废纸篓即可。";
}

async function copyText(text) {
  try { await navigator.clipboard.writeText(text); }
  catch {
    const t = el("textarea", { value: text });
    document.body.append(t); t.select(); document.execCommand("copy"); t.remove();
  }
  toast("已复制 " + text);
}

// ---------- 加速（首页） ----------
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
    return { name, label: i.label || name, kind: i.kind || "other", ip: i.ipv4 || i.ipv6 || "",
      used: !chosen || chosen.has(name), healthy: !!(l && l.Healthy), rx: l ? l.RxRate : 0,
      bytes: l ? l.RxBytes + l.TxBytes : 0, active: l ? l.Active : 0,
      weight: (S.cfg && S.cfg.weights && S.cfg.weights[name]) || 1 };
  });
}
const goodNets = () => netList().filter((n) => n.used && n.healthy);

// What a second network could be, given the one there is.
function addNetIdeas(kind) {
  const phone = "用数据线连上手机，打开手机的“个人热点”（iPhone）或“USB 网络共享”（安卓）";
  if (kind === "wifi") return ["插上网线（电脑没有网口可以用 USB 网卡）", phone];
  if (kind === "phone") return ["连上 Wi-Fi", "插上网线"];
  return ["连上 Wi-Fi", phone];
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
    toast(on ? "已开始加速：所有程序都会同时使用多条网络" : "已停止加速，网络设置已还原");
  } catch (e) {
    toast((on ? "开启失败：" : "关闭失败：") + e.message, true);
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
    ? "双击 LinkFusion-Setup.exe，在弹窗里点“是”。如果出现“Windows 已保护你的电脑”，点“更多信息 → 仍要运行”。装好后从“开始”菜单打开 LinkFusion。"
    : "先退出本程序（点菜单栏的 LinkFusion 图标 → 退出），再双击安装包 LinkFusion-….pkg，一路点“继续”，最后输入开机密码。装好后 LinkFusion 会自动打开。";
}

function renderAccel() {
  const s = accelState();
  const nets = goodNets();
  const total = nets.reduce((a, n) => a + n.rx, 0);
  $("#accel-btn").className = "accel-btn " + s;
  $("#accel-label").textContent = { on: "加速中", ready: "开始加速", busy: "请稍候…", locked: "需要安装", offline: "未连接" }[s];
  const T = {
    offline: ["没有连接到 LinkFusion", "请退出后重新打开 LinkFusion。"],
    on: [`正在加速 · 同时使用 ${nets.length} 条网络`, ["当前下载 ", el("b", {}, rate(total)), "。Steam、浏览器、游戏等所有程序都在用多条网络，再点一次停止。"]],
    busy: ["正在切换…", "正在设置路由和 DNS，几秒钟就好。"],
    locked: ["还差一步：安装 LinkFusion", "现在是免安装试用，还不能接管 Steam 等程序。" + installText()],
    ready: ["还没开始加速", "点上面的按钮，Steam、浏览器、游戏等所有程序都会同时使用多条网络。"],
  }[s];
  $("#accel-title").textContent = T[0];
  $("#accel-sub").replaceChildren(...[].concat(T[1]));
  renderNets(s);
  renderTip(nets);
}

function renderNets(state) {
  const all = netList();
  const good = all.filter((n) => n.used && n.healthy).length;
  $("#nets-sum").textContent = all.length ? `${good} 条能用` : "";
  const cards = all.map((n) => {
    const cls = !n.used ? "off" : n.healthy ? "" : "bad";
    const status = !n.used ? el("span", {}, "没有使用（可在“高级 → 线路与接入”打开）")
      : n.healthy ? el("span", { class: "ok-text" }, "✓ 能上网") : el("span", { class: "bad-text" }, "✗ 连不上外网");
    return el("div", { class: "net " + cls },
      el("span", { class: "net-ic" }, el("svg", {}, svgUse(KIND_ICON[n.kind] || "i-net"))),
      el("div", { class: "net-body" },
        el("div", { class: "net-name", title: n.name }, n.label),
        el("div", { class: "net-meta" }, status, n.ip ? " · " + n.ip : ""),
        n.kind === "phone" && n.used ? phoneUsage(n) : null),
      n.used && n.healthy && state === "on" ? el("span", { class: "net-speed" }, rate(n.rx)) : null);
  });
  if (good < 2) {
    cards.push(el("div", { class: "net net-add" },
      el("span", { class: "net-ic" }, "+"),
      el("div", { class: "net-body" }, el("div", { class: "net-name" }, "再连一条网络"), el("div", { class: "net-meta" }, "连好后会自动出现在这里"))));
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
    const v = prompt("手机流量用到多少 GB 时提醒你？（填 0 表示不提醒）", lim || 2);
    if (v === null) return;
    const g = parseFloat(v);
    if (!(g >= 0)) { toast("请填一个数字", true); return; }
    localStorage.setItem("lf-phone-limit-gb", String(g));
    renderAccel();
  } }, lim ? `上限 ${lim} GB` : "设流量上限");
  return el("div", { class: "net-meta" + (over ? " bad-text" : "") },
    el("span", { title: "LinkFusion 这次启动以来经过手机网络的流量" }, `已用 ${bytes(n.bytes)}`), n.weight < 1 ? "（少用）" : "", " · ", set);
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
  if (over) {
    tip.className = "tip";
    tip.replaceChildren(el("div", {},
      el("h4", {}, `手机流量已经用了 ${bytes(over.bytes)}，超过你设的 ${phoneLimit()} GB`),
      el("p", {}, "可以让它少分一点下载，或者先不用它。"),
      el("div", { class: "actions left" },
        el("button", { class: "btn primary", onclick: () => setWeight(over.name, 0.2) }, "让手机网络少分一点"),
        el("button", { class: "btn", onclick: () => toggleIface(over.name, false) }, "先不用它"))));
    return;
  }
  if (single) {
    tip.className = "tip info";
    tip.replaceChildren(el("div", {},
      el("h4", {}, "现在只有 1 个连接在下载，所以只用上了一条网络"),
      el("p", {}, "LinkFusion 把不同的连接分到不同的网络上，不会把一个连接拆开。Steam、浏览器下载、多线程下载工具会开很多连接，能叠加；只开一个连接的下载（有些网盘、视频）不会变快。")));
    return;
  }
  if (nets.length === 0) {
    tip.className = "tip";
    tip.replaceChildren(el("div", {}, el("h4", {}, "没有能上网的网络"), el("p", {}, "检查一下网线、Wi-Fi 是否连好。")));
  } else if (nets.length === 1) {
    tip.className = "tip";
    tip.replaceChildren(el("div", {},
      el("h4", {}, `只有 1 条网络（${nets[0].label}），加速不会有效果`),
      el("p", {}, "再连一条不同的网络，任选一种："),
      el("ul", {}, ...addNetIdeas(nets[0].kind).map((t) => el("li", {}, t)))));
  } else {
    tip.className = "tip info";
    tip.replaceChildren(el("div", {},
      el("h4", {}, "提示"),
      el("p", {}, "几条网络必须是真正不同的线路才能叠加（例如宽带 + 手机流量）。网线和 Wi-Fi 如果接的是同一个路由器，速度还是那一条宽带的。点下面的“测一下”看实际效果。")));
  }
}

async function runSpeed(btn, out) {
  const old = btn.textContent;
  btn.disabled = true;
  btn.textContent = "测速中…";
  out.textContent = "正在同时用所有网络下载，约 12 秒…";
  const sum = {};
  let n = 0;
  const timer = setInterval(async () => {
    const st = await api("GET", "/v1/status").catch(() => null);
    if (!st) return;
    n++;
    for (const l of st.links) sum[l.Name] = (sum[l.Name] || 0) + l.RxRate;
  }, 1000);
  try {
    const r = await fetch("/app/speedtest", { method: "POST" });
    const d = await r.json();
    if (!r.ok) throw new Error(d.error || r.statusText);
    const parts = Object.entries(sum).filter(([, v]) => v / Math.max(n, 1) > 20 * 1024)
      .map(([k, v]) => `${labelOf(k)} ${rate(v / Math.max(n, 1))}`);
    out.textContent = `合并速度 ${rate(d.rate)}` + (parts.length > 1 ? `（${parts.join(" + ")}）` : parts.length === 1 ? `（只有 ${parts[0]} 在跑）` : "") +
      (d.source ? ` · 测速服务器：${d.source}` : "");
  } catch (e) {
    out.textContent = "测速失败：" + e.message;
  } finally {
    clearInterval(timer);
    btn.disabled = false;
    btn.textContent = old;
  }
}

// ---------- 示例：Steam ----------
function renderSteam() {
  if (!$("#w1")) return;
  const st = S.status, nets = goodNets(), c = caps(), s = accelState();
  const ok = [nets.length >= 2, !!st && !c.tun, s === "on"];
  const one = nets[0];
  $("#w1-status").replaceChildren(ok[0]
    ? el("span", { class: "ok-text" }, `✓ 已连上 ${nets.length} 条：${nets.map((n) => n.label).join("、")}`)
    : el("div", {}, el("span", { class: "bad-text" }, nets.length ? `✗ 现在只有 1 条（${one.label}）` : "✗ 没有检测到能上网的网络"),
        one ? el("ul", {}, ...addNetIdeas(one.kind).map((t) => el("li", {}, t))) : null));
  const installed = st && (S.info.mode === "service" || !c.tun);
  $("#w2-text").textContent = installed ? "已经装好了，这一步不用做。" : installText();
  $("#w2-status").replaceChildren(installed ? el("span", { class: "ok-text" }, "✓ 已安装，后台服务在运行") : el("span", { class: "bad-text" }, "✗ 还没安装（现在是免安装试用）"));
  $("#w3-status").replaceChildren(ok[2] ? el("span", { class: "ok-text" }, "✓ 加速中") : s === "busy" ? "正在开启…" : "");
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
    ...(live.length ? [bar("合计", total, "total", `linear-gradient(90deg, ${cssVar("--accent")}, ${cssVar("--accent-2")})`)] : []));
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

// ---------- 线路与接入（高级） ----------
function renderHome() {
  const st = S.status;
  const stateEl = $("#state");
  stateEl.className = "state";
  if (!st) {
    $("#state-text").textContent = "未连接到 LinkFusion";
    stateEl.classList.add("err");
    return;
  }
  const healthy = st.links.filter((l) => l.Healthy).length;
  if (st.running) {
    stateEl.classList.add("on");
    $("#state-text").textContent = `聚合中 · ${healthy} 条线路可用，共 ${st.links.length} 条` +
      (st.tun ? ` · 虚拟网卡 ${st.tun} 已接管全部流量` : "");
  } else if (st.error) {
    stateEl.classList.add("err");
    $("#state-text").textContent = "启动失败：" + st.error;
  } else {
    $("#state-text").textContent = "已停止";
  }
  $("#toggle").textContent = st.running ? "停止聚合" : "开启聚合";
  $("#toggle").classList.toggle("primary", !st.running);
  $("#hero-links").replaceChildren("线路 ", el("b", {}, `${healthy} / ${st.links.length}`), " 可用");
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
    n.textContent = on ? onText : need || (st.running ? "" : "开启聚合后可用");
  };
  note("#mn-sysproxy", st.systemProxy, "已开启 · 系统代理指向 LinkFusion", c.sysproxy);
  note("#mn-tun", !!st.tun, `已开启 · ${st.tun} 接管全部流量`, c.tun);
  $("#mc-sysproxy").classList.toggle("on", !!st.systemProxy);
  $("#mc-tun").classList.toggle("on", !!st.tun);

  $("#t-rx").textContent = st.running ? rate(st.rxRate) : "–";
  $("#t-tx").textContent = st.running ? rate(st.txRate) : "–";
  $("#t-conns").textContent = st.running ? st.conns : "–";
  $("#t-total").textContent = bytes(st.rxBytes);

  // banner
  const b = $("#banner");
  let msg = "";
  if (st.running && st.links.length === 0) msg = "没有可用的网卡，流量暂时走系统默认线路。";
  else if (st.running && healthy === 0) msg = "所有线路都探测不到外网，请检查网络。";
  else if (st.running && healthy === 1 && st.links.length > 1) msg = "只有 1 条线路可用，暂时无法叠加速度。";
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
    if (!st.running) pill = el("span", { class: "pill off" }, "未运行");
    else if (!inUse) pill = el("span", { class: "pill off" }, "未参与");
    else if (!l) pill = el("span", { class: "pill off" }, "未启用");
    else pill = l.Healthy ? el("span", { class: "pill ok" }, "正常") : el("span", { class: "pill bad" }, "断线");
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
    el("button", { class: "icon-btn", title: "复制", onclick: () => copyText(v) }, el("svg", {}, svgUse("i-copy"))));
  box.replaceChildren(...[st.socks && row("SOCKS5", st.socks), st.http && row("HTTP", st.http)].filter(Boolean));
  if (!box.children.length) box.append(el("span", { class: "muted small" }, "代理端口都关了，可在“设置”里打开"));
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
    toast("至少要保留一张网卡", true);
    return;
  }
  const next = cloneCfg();
  next.interfaces = all.every((n) => list.includes(n)) ? [] : list;
  if (!(await saveConfig(next, on ? `${name} 已加入聚合` : `${name} 已退出聚合`)) && input) input.checked = !on;
}

async function setWeight(name, v) {
  const w = parseFloat(v);
  if (!(w > 0)) { toast("权重要大于 0", true); return; }
  const next = cloneCfg();
  if (w === 1) delete next.weights[name]; else next.weights[name] = w;
  await saveConfig(next, `${name} 的权重改为 ${w}`);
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
  toast(on ? "正在开启虚拟网卡…" : "正在关闭虚拟网卡…");
  try {
    await api("POST", "/v1/tun", { enabled: on });
    await loadConfig();
    toast(on ? "虚拟网卡已开启：所有程序都走聚合" : "虚拟网卡已关闭，路由和 DNS 已还原");
  } catch (err) {
    e.target.checked = !on;
    toast("虚拟网卡：" + err.message, true);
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
    toast(on ? "系统代理已指向 LinkFusion" : "系统代理已还原");
  } catch (err) {
    e.target.checked = !on;
    toast("系统代理：" + err.message, true);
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
  g.fillText("10 分钟前", left, h - 4);
  g.textAlign = "right"; g.fillText("现在", w - 4, h - 4);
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
    ...(series.length > 1 ? [el("span", {}, el("i", { style: "background:" + text + ";opacity:.55" }), "合计")] : []));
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
    sel.replaceChildren(el("option", { value: "" }, "全部线路"), ...links.map((l) => el("option", { value: l }, l === "direct" ? "直连" : l)));
    sel.value = links.includes(v) ? v : "";
  }
  $("#conn-count").textContent = `${list.length} 个连接` + (rows.length !== list.length ? `，显示 ${rows.length} 个` : "");
  const t = Date.now();
  $("#conns").replaceChildren(...rows.slice(0, 500).map((c) => el("tr", {},
    el("td", { class: "trunc" }, c.process || "未知", c.network === "udp" ? el("span", { class: "pill", style: "margin-left:6px" }, "UDP") : null),
    el("td", { class: "trunc mono small", title: c.target }, c.target),
    el("td", {}, c.link === "direct" ? "直连" : c.link),
    el("td", { class: "small muted" }, c.rule === "default" ? "默认（聚合）" : c.rule),
    el("td", { class: "num" }, dur(t - new Date(c.started).getTime())),
    el("td", { class: "num" }, rate(c.rxRate)),
    el("td", { class: "num" }, rate(c.txRate)),
    el("td", { class: "num" }, bytes(c.rx)))));
  $("#conns-empty").hidden = rows.length > 0;
}
$("#conn-search").addEventListener("input", pollConns);
$("#conn-link").addEventListener("change", pollConns);

// ---------- rules ----------
const KINDS = [
  ["process", "程序名"], ["domain", "完整域名"], ["domain-suffix", "域名后缀"],
  ["domain-keyword", "域名关键词"], ["ip-cidr", "IP / 网段"], ["port", "端口"],
];
const PLACEHOLDER = {
  process: "如 WeChat、chrome", domain: "如 www.example.com", "domain-suffix": "如 example.com",
  "domain-keyword": "如 tracker", "ip-cidr": "如 10.0.0.0/8", port: "如 22 或 6000-7000",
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
  const opts = [["aggregate", "聚合"], ["direct", "直连"], ["reject", "拒绝"]];
  const names = S.ifaces.map((i) => i.name);
  if (cur && cur.startsWith("interface:") && !names.includes(cur.slice(10))) names.push(cur.slice(10));
  for (const n of names) opts.push(["interface:" + n, "只走 " + n]);
  return opts.map(([v, t]) => el("option", { value: v, selected: v === cur }, t));
}

let dragFrom = -1;
function renderRules(badIndex = -1) {
  $("#builtin").checked = S.builtin;
  const tbody = $("#rules");
  tbody.replaceChildren(...S.rules.map((r, i) => {
    const kind = el("select", { class: "input", onchange: (e) => { r.kind = e.target.value; setRulesDirty(true); renderRules(); } },
      KINDS.map(([v, t]) => el("option", { value: v, selected: v === r.kind }, t)));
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
      el("td", { class: "handle", title: "拖动排序" }, "⋮⋮"),
      el("td", {}, kind), el("td", {}, value), el("td", {}, action),
      el("td", {},
        el("button", { class: "icon-btn", title: "上移", onclick: move(-1) }, "↑"),
        el("button", { class: "icon-btn", title: "下移", onclick: move(1) }, "↓"),
        el("button", { class: "icon-btn", title: "删除", onclick: () => { S.rules.splice(i, 1); setRulesDirty(true); renderRules(); } }, "✕")));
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
  if (empty >= 0) { renderRules(empty); toast(`第 ${empty + 1} 条规则没有填值`, true); return; }
  const next = cloneCfg();
  next.rules = S.rules.map((r) => ({ match: r.kind + ":" + r.value.trim(), action: r.action }));
  next.builtinRules = S.builtin;
  try {
    await api("PUT", "/v1/config", next);
    S.cfg = next;
    setRulesDirty(false);
    renderRules();
    toast("规则已保存，新连接立即生效");
  } catch (e) {
    const m = /rule (\d+)/.exec(e.message);
    renderRules(m ? Number(m[1]) - 1 : -1);
    toast("保存失败：" + e.message, true);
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
    if (!Array.isArray(list)) throw new Error("要是一个数组");
    list = list.map((r, i) => {
      if (!r || typeof r.match !== "string" || typeof r.action !== "string" || !r.match.includes(":")) throw new Error(`第 ${i + 1} 条格式不对`);
      const j = r.match.indexOf(":");
      return { kind: r.match.slice(0, j), value: r.match.slice(j + 1), action: r.action };
    });
  } catch (e) {
    toast("导入失败：" + e.message, true);
    return;
  }
  S.rules = list;
  setRulesDirty(true);
  renderRules();
  $("#io-dialog").close();
  toast(`已导入 ${list.length} 条，点“保存”后生效`);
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
  if (!next.socks && !next.http) { toast("SOCKS5 和 HTTP 至少要开一个", true); return; }
  if (await saveConfig(next, "设置已保存")) {
    S.settingsDirty = false;
    $("#settings-save").disabled = true;
  }
});

// ---------- 体检 ----------
const VERDICT = { good: "良好", warn: "注意", bad: "有问题" };
const ISSUE = {
  unreachable: "完全不通", "high-loss": "丢包严重", loss: "有丢包", "high-latency": "延迟高", "high-jitter": "抖动大", "no-interfaces": "没有找到网卡",
  "dns-failed": "DNS 解析失败", "slow-dns": "DNS 慢", "no-gateway": "找不到网关", "bind-failed": "网卡绑定没生效",
  "no-links": "没有可用的网卡", "single-link": "只有一条线路，无法叠加", "same-exit-ip": "多条线路出口 IP 相同（可能是同一条宽带）",
  "leftover-sysproxy": "上次异常退出，系统代理没还原", "leftover-tun": "上次异常退出，路由/DNS 没还原",
  "not-running": "LinkFusion 未开启（体检直接测网卡）", "tun-conflict": "检测到其他 VPN / 虚拟网卡",
};
const BIND = { ok: "生效", failed: "没生效", skipped: "未测", unknown: "无法判断" };
const ms = (v) => (v == null ? "–" : Math.round(v) + " ms");

async function runDoctor() {
  const btn = $("#doc-run");
  const bind = $("#doc-bind").checked;
  btn.disabled = true;
  btn.textContent = "体检中…";
  $("#doc-sub").textContent = bind ? "正在测试，约需 15–30 秒（每条线路会下载约 2 MB）…" : "正在测试，约需 5 秒…";
  try {
    renderDoctor(await api("GET", "/v1/diagnose" + (bind ? "" : "?bind=0")));
  } catch (e) {
    toast("体检失败：" + e.message, true);
  } finally {
    btn.disabled = false;
    btn.textContent = "重新体检";
    $("#doc-sub").textContent = "逐条线路测延迟、丢包、抖动、DNS、网关，并验证流量确实从指定网卡出去";
  }
}

function renderDoctor(r) {
  const v = $("#doc-verdict");
  v.hidden = false;
  v.className = "verdict " + r.verdict;
  v.textContent = { good: "网络状况良好", warn: "能用，但有需要注意的地方", bad: "发现问题，见下方说明" }[r.verdict] +
    `（${(r.links || []).length} 条线路，用时 ${(r.duration || 0).toFixed(1)} 秒）`;
  const tb = $("#doc-links");
  tb.replaceChildren();
  const issues = [];
  for (const l of r.links || []) {
    const dns = l.dnsOk ? ms(l.dnsTime) : el("span", { class: "tag bad" }, "失败");
    const bind = el("span", { class: "tag " + ({ ok: "good", failed: "bad" }[l.bind] || ""), title: l.bindDetail || "" }, BIND[l.bind] || l.bind);
    tb.append(el("tr", {},
      el("td", {}, el("b", {}, l.name), el("div", { class: "muted small" }, l.ipv4 || l.ipv6 || "")),
      el("td", {}, el("span", { class: "tag " + l.verdict }, VERDICT[l.verdict] || l.verdict)),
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
    (i.who ? i.who + "：" : "") + (ISSUE[i.code] || i.code), i.detail ? el("span", { class: "muted" }, " — " + i.detail) : null)));
  $("#doc-issues").hidden = issues.length === 0;
}

async function makeReport() {
  const btn = $("#rep-make");
  btn.disabled = true;
  btn.textContent = "生成中（约 20 秒）…";
  try {
    const r = await fetch("/app/report", { method: "POST" });
    const d = await r.json();
    if (!r.ok) throw new Error(d.error || r.statusText);
    $("#rep-path").textContent = "已保存：" + d.path;
    $("#rep-reveal").hidden = false;
    toast("诊断报告已保存到桌面");
  } catch (e) {
    toast("生成失败：" + e.message, true);
  } finally {
    btn.disabled = false;
    btn.textContent = "一键生成";
  }
}

async function loadClash() {
  const t = $("#clash-text");
  try {
    const r = await fetch("/api/v1/clash");
    const text = await r.text();
    if (!r.ok) {
      let msg = text;
      try { msg = JSON.parse(text).error; } catch { /* plain */ }
      throw new Error(msg);
    }
    t.value = text;
  } catch (e) {
    t.value = "# 无法生成：" + e.message;
  }
}

async function copyClash() {
  const t = $("#clash-text");
  try {
    await navigator.clipboard.writeText(t.value);
  } catch {
    t.select();
    document.execCommand("copy");
  }
  toast("已复制");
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
  $("#mode").textContent = { service: "后台服务模式", cli: "命令行模式", builtin: "内置模式" }[S.info.mode] || "";
  $("#mode").title = { service: "LinkFusion 作为后台服务运行，开机自动启动；关闭这个窗口不影响聚合",
    builtin: "LinkFusion 在这个程序里运行，退出程序就停止聚合", cli: "正在控制终端里运行的 linkfusion" }[S.info.mode] || "";
  fillGuide();
  $("#ver").textContent = S.info.version ? "版本 " + S.info.version : "";
  try {
    await Promise.all([loadConfig(), loadIfaces()]);
  } catch (e) {
    toast("读取配置失败：" + e.message, true);
  }
  await tick();
  show(currentPage());
  setInterval(tick, 1000);
  setInterval(loadIfaces, 5000);
  checkUpdate();
  setInterval(checkUpdate, 6 * 3600 * 1000);
}

// ---------- 新版本提醒 ----------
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
    u.download ? el("button", { class: "btn primary", onclick: () => open(u.download) }, "下载新版") : null,
    u.page ? el("button", { class: "btn", onclick: () => open(u.page) }, "看看改了什么") : null,
    el("button", { class: "btn ghost", onclick: () => { localStorage.setItem("lf-skip-update", u.latest); bar.hidden = true; } }, "这个版本先不更新"));
  bar.replaceChildren(el("div", {},
    el("h4", {}, `有新版本 ${u.latest}（你现在用的是 ${u.current}）`),
    el("p", {}, "下载后直接安装即可覆盖旧版，设置会保留。"), actions));
  bar.hidden = false;
}
init();
