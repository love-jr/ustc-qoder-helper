"use strict";
const $ = (s) => document.querySelector(s);
const h = (s) =>
  String(s ?? "").replace(
    /[&<>"']/g,
    (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c],
  );
const icon = (name, cls = "") => `<svg aria-hidden="true" class="${cls}"><use href="#i-${name}"/></svg>`;
const labels = {
  online: "已连接",
  otp: "等待验证",
  error: "同步异常",
  login: "需要登录",
  new: "待登录",
};
const cats = { all: "全部", daily: "每日", monthly: "每月", invite: "悬赏", other: "其他" };
const claimRules = [
  { key: "auto_daily", name: "每日任务" },
  { key: "auto_checkin", name: "签到" },
  { key: "auto_monthly", name: "每月任务" },
  { key: "auto_invite", name: "悬赏任务" },
];
function activeRule(a, key) {
  return a.enabled && a[key] && (key !== "auto_checkin" || a.auto_daily);
}
function ruleSummary(a) {
  return claimRules
    .map(({ key, name }) => {
      const on = activeRule(a, key);
      const action = key === "auto_checkin" ? "签到" : "领取";
      const mode = on ? "自动" + action : a[key] ? "已暂停" : "手动" + action;
      return `<div class="between rule">${name} <b class="${on ? "active" : ""}">${mode}</b></div>`;
    })
    .join("");
}
function mobileSummary(a) {
  const active = claimRules
    .filter(({ key }) => activeRule(a, key))
    .map(({ name }) => name.replace("任务", ""));
  return active.length ? "自动领取 · " + active.join("、") : "已关闭自动领取";
}
const threshold = (a) => a.snapshot?.quota?.threshold ?? a.threshold;
const renewalStatus = (w) => w.auto_renew === true ? "已开启" : w.auto_renew === false ? "未开启" : "待确认";
const number = (x) => Number(x).toLocaleString("zh-CN", { maximumFractionDigits: 4 });
const dialog = $("#modal");
const link = "https://tokenworks.ustc.edu.cn/qoder/";
const current = () => accounts.find((a) => a.id === aid);
let accounts = [],
  aid = "",
  tab = "board",
  category = "all",
  sending = false,
  toastTimer;
let lastFetch = 0;
let loaded = false;
const fmt = (t, full = false) =>
  !t
    ? "暂无"
    : new Intl.DateTimeFormat("zh-CN", {
        timeZone: "Asia/Shanghai",
        ...(full ? { month: "2-digit", day: "2-digit" } : {}),
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        hourCycle: "h23",
      }).format(new Date(t * 1000));
function toast(msg) {
  clearTimeout(toastTimer);
  $("#toast").textContent = msg;
  $("#toast").hidden = false;
  toastTimer = setTimeout(() => ($("#toast").hidden = true), 4000);
}
async function api(path, body, method) {
  const r = await fetch("/api/" + path, {
    method: method || (body ? "POST" : "GET"),
    headers: { "Content-Type": "application/json", "X-Qoder-UI": "1" },
    body: body ? JSON.stringify(body) : undefined,
  });
  const data = await r.json().catch(() => ({}));
  if (!r.ok) {
    throw Error(data.error || "服务异常，请稍后重试");
  }
  return data;
}
async function load(quiet = false) {
  const stamp = ++lastFetch;
  try {
    const list = await api("accounts");
    if (stamp !== lastFetch || (quiet && (sending || dialog.open))) return;
    if (!Array.isArray(list)) throw Error("无法读取账号列表");
    if (loaded && quiet && JSON.stringify(list) === JSON.stringify(accounts)) return;
    accounts = list;
    if (!current()) aid = accounts[0]?.id || "";
    loaded = true;
    render();
  } catch (e) {
    if (stamp !== lastFetch || loaded) return;
    $("#main").innerHTML = `<section class="card blank" role="alert">
      <h2>暂时无法加载账号</h2><p>${h(e.message)}</p>
      <button class="primary" data-do="retry">${icon("sync")}重试</button></section>`;
  }
}
function render() {
  const a = current();
  document
    .querySelectorAll("nav button")
    .forEach((b) => b.classList.toggle("current", tab === b.dataset.value));
  $("#side").innerHTML =
    `<div class="card accounts">
    <div class="between"><h2>我的账号 <small>${accounts.length}</small></h2>
    <button class="icon" data-do="add" title="添加账号" aria-label="添加账号">${icon("plus")}</button></div>
    <div class="acclist">${
      accounts
        .map(
          (
            x,
          ) => `<button data-do="select" data-value="${x.id}" class="acc ${x.id === aid ? "current" : ""}">
      <span class="avatar">${h((x.label || x.username).slice(0, 2))}</span>
      <span class="label">${h(x.label || x.username)}<small class="status ${x.state}">${x.busy ? "同步中" : labels[x.state]}</small></span>
    </button>`,
        )
        .join("") || '<p class="small sidebar-note">还没有关联账号</p>'
    }</div></div>` +
    (!a
      ? ""
      : `<div class="card rules"><h3>领取设置</h3>
      ${a.snapshot?.wallet ? `<div class="between rule">任务积分 <b>完成即可领取</b></div>`
        : `<div class="between rule">使用率阈值 <b>${a.follow_site ? "跟随官网 · " : ""}${threshold(a)}%</b></div>`}
      <div class="between rule">自动检查 <b>${a.enabled ? "每 " + a.interval + " 分钟" : "已暂停"}</b></div>
      ${ruleSummary(a)}
      <button class="outline wide sm" data-do="settings">${icon("settings")}账号设置</button>
    </div><p class="sidebar-note">助手只检查并领取积分。任务需要你在对应的校园服务中完成。</p>`);
  if (!a) {
    $("#main").innerHTML = `<section class="card blank"><div class="bigicon">${icon("user")}</div>
    <h2>添加第一个科大账号</h2><p>登录统一身份认证后，在这里查看 Qoder 额度、任务完成情况和可领取的积分。</p>
    <button class="primary" data-do="add">${icon("plus")}添加账号</button></section>`;
    return;
  }
  const busy = sending || a.busy;
  const heading = `<div class="between title"><div><h1>${tab === "board" ? "任务看板" : "操作记录"}</h1>
      <p>${h(a.username)} · ${a.checked_at ? "同步于 " + fmt(a.checked_at, true) : "尚未同步"}</p></div>
      <div class="buttons"><button class="outline" data-do="settings" aria-label="账号设置">${icon("settings")}<span class="settings-text">设置</span></button>
      <button class="primary" data-do="sync" title="${a.enabled ? "刷新任务并按已开启的规则领取" : "只刷新任务状态"}" ${busy ? "disabled" : ""}>${icon("sync", busy ? "spin" : "")}${busy ? "同步中" : "立即同步"}</button></div></div>`;
  const notice =
    a.state === "online" && !a.message.includes("待核实")
      ? ""
      : `<div class="notice">${icon("info")}${h(a.message)}
      <div class="buttons">${
        a.state === "otp"
          ? '<button class="primary sm" data-do="otp">短信验证</button>'
          : a.state === "login"
            ? '<button class="primary sm" data-do="login">重新登录</button>'
            : ""
      }
      <a href="${link}" target="_blank" rel="noreferrer">查看官网 ${icon("ext")}</a></div></div>`;
  $("#main").innerHTML = heading + notice + (tab === "events" ? events(a) : board(a));
}
function events(a) {
  return `<section class="card board"><div class="between board-head"><h2>最近操作</h2><small>北京时间 · 最多保留 100 条</small></div>${
    (a.events || [])
      .map(
        (e) =>
          `<div class="record"><span class="record-dot ${e.kind}"></span><small>${fmt(e.time, true)}</small><span>${h(e.message)}</span></div>`,
      )
      .join("") || '<p class="blank">暂无记录</p>'
  }</section>`;
}
function initialGrant(a, available) {
  const grant = a.snapshot.initial;
  if (!grant) return "";
  const auto = claimRules.some(({ key }) => activeRule(a, key));
  const detail = grant.can_claim
    ? "领取后才能解锁任务奖励。" + (auto ? "下次检查时会优先领取。" : "请手动领取。")
    : grant.reason;
  return `<section class="card initial-grant">
    ${icon("gift")}<div><h3>首次额度 ${grant.amount ? `<span class="reward">+${number(grant.amount)}</span>` : ""}</h3>
    <p>${h(detail)}</p></div>
    ${grant.can_claim ? `<button class="sm primary" data-do="claim-initial" ${available ? "" : "disabled"}>领取首次额度</button>` : ""}
  </section>`;
}
function walletInfo(w) {
  const next = w.next_amount ? `下一笔 ${h(w.next_amount)} 积分${w.next_expiry ? " · " + h(w.next_expiry) : ""}` : "";
  return `<section class="card wallet-info">
    ${icon("gift")}<div>
    <h3>${next || "完成任务即可领取，积分由官网按顺序发放"}</h3>
    <p>${w.conditions ? "续领条件　" + h(w.conditions) : "发放条件和到账时间以官网为准。"}</p>
    ${w.auto_renew !== true ? '<p class="warning">尚未确认自动续领已开启，助手将在下次同步时重新检查。</p>' : ""}
    </div><a href="${link}" target="_blank" rel="noreferrer">额度明细 ${icon("ext")}</a>
  </section>`;
}
function board(a) {
  const s = a.snapshot;
  if (!s?.tasks)
    return `<div class="card blank"><span class="bigicon">${icon("lock")}</span><h2>等待首次同步</h2>
    <p>登录并完成验证后，会显示这个账号的额度和任务。</p></div>`;
  const q = s.quota, w = s.wallet,
    rate = q.rate === null ? "—" : q.rate;
  const tasks = s.tasks.filter((t) => category === "all" || category === t.category);
  const available = a.state === "online" && !a.busy && !sending;
  const count = s.tasks.filter((t) => t.can_claim).length;
  const meterStatus = w ? "自动续领" + renewalStatus(w) : s.initial
    ? "任务尚未解锁"
    : q.met ? "已达阈值" : q.gap ? "还差 " + number(q.gap) + " 积分" : q.met === false ? "未达阈值" : "精度不足";
  const result = `<div class="summary">
    <section class="meter"><div class="art"><span></span><span></span><span></span><span></span></div>
      <div class="between"><h3>额度使用率</h3><span class="chip ${(w ? w.auto_renew : q.met && !s.initial) ? "ok" : ""}">${meterStatus}</span></div>
      <div class="rate">${q.mode === "rounded" ? "≈ " : ""}${h(rate)}<span>%</span></div>
      <div class="track"><div class="progress"></div><div class="tick"></div></div>
      ${w ? `<div class="between"><small>当前可用 ${h(w.available || "—")}</small><small>待发放 ${h(w.pending || "—")}</small></div>`
        : `<div class="between"><small>${q.used !== null && q.total !== null ? "已用 " + number(q.used) + " / " + number(q.total) : q.mode === "rounded" ? "官网显示值" : "未获取用量明细"}</small><small>任务阈值 ${threshold(a)}%</small></div>`}
    </section>
    <section class="card stat"><h3>任务概况</h3><div class="two"><div><small>已完成</small>
      <strong>${s.tasks.filter((t) => t.done).length}<small> / ${s.tasks.length}</small></strong></div>
      <div><small>可领取</small><strong class="accent">${a.state === "online" ? count : "—"}</strong></div></div>
      <small>${icon("clock")}${!a.enabled ? "已暂停自动检查" : a.next_check ? "下次检查 " + fmt(a.next_check) : "等待恢复检查"}</small>
      ${a.enabled ? `<small class="mobile-summary">${icon("gift")}${mobileSummary(a)}</small>` : ""}
    </section>
    </div>
    ${initialGrant(a, available)}
    ${w ? walletInfo(w) : !s.initial && q.met === null ? `<div class="notice">${icon("info")}${h(q.reason)}</div>` : ""}
    <section class="card board">
      <div class="between board-head"><h2>积分任务</h2><div class="filters">${Object.entries(cats)
        .filter(([k]) => k === "all" || k === category || s.tasks.some((t) => t.category === k))
        .map(
          ([k, v]) =>
            `<button class="${category === k ? "current" : ""}" data-do="filter" data-value="${k}">${v}</button>`,
        )
        .join("")}</div></div>
      ${tasks.map((t) => taskRow(t, available, s)).join("") || '<p class="blank">当前分类暂无任务</p>'}
    </section>`;
  queueMicrotask(() => {
    const bar = $(".progress");
    if (bar) {
      bar.style.width = Math.min(100, Math.max(0, Number(q.rate) || 0)) + "%";
      $(".tick").hidden = !!w && q.site_threshold == null;
      $(".tick").style.left = (w ? q.site_threshold : threshold(a)) + "%";
    }
  });
  return result;
}
function taskRow(t, available, snapshot) {
  const ico =
    new Map([
      ["iwan", "wifi"],
      ["nfc", "card"],
      ["card", "card"],
      ["checkin", "calendar"],
      ["tokenworks", "bolt"],
      ["ustcapp", "user"],
    ]).get(t.id) || "gift";
  const checkin = snapshot.wallet && t.id === "checkin";
  const status = t.claimed
    ? checkin ? "已签到" : "已领取"
    : t.guarded
      ? "待核实"
      : t.done === true
        ? "已完成"
        : t.done === false
          ? "待完成"
          : "待核验";
  const hasReason = t.reason && t.reason !== snapshot.quota.reason && !t.claimed && (!snapshot.initial || t.guarded);
  const text = hasReason ? t.reason : checkin && t.claimed ? "今日已签到" : t.description || t.status;
  return `<article class="task"><span class="taskicon ${t.category}">${icon(ico)}</span>
    <div><h3>${h(t.title)}<span class="chip">${cats[t.category]}</span></h3>
      <p class="${t.done && hasReason ? "reason" : ""}">${h(text)}</p></div>
    <span class="reward">${h(t.amount)}</span>
    ${
      t.can_claim
        ? `<button class="sm primary" data-do="claim" data-value="${h(t.id)}" ${!available ? "disabled" : ""}>${checkin ? "今日签到" : t.id === "checkin" ? "签到领取" : icon("gift") + "领取"}</button>`
        : `<span class="chip ${t.guarded ? "warn" : t.done ? "ok" : ""}">${t.claimed ? icon("check") : ""}${status}</span>`
    }</article>`;
}

const checked = (flag) => (flag ? "checked" : "");
function options(a = {}) {
  const wallet = !a.snapshot || a.snapshot.wallet;
  return `<label>账号备注<input name="label" maxlength="32" value="${h(a.label)}" placeholder="选填，例如实验室"></label>
    ${wallet ? `<p>同步时会开启官网自动续领。签到和已完成任务可直接领取，积分按官网规则排队发放。</p>` : `
    <label class="check switch"><span>跟随官网阈值<small>读取失败时用自定值，始终遵守官网门槛</small></span><input name="follow_site" type="checkbox" ${checked(a.follow_site ?? true)}></label>
    <div class="two">
      <label>自定阈值（%）<input name="threshold" type="number" min="0" max="100" step="0.01" required value="${a.threshold ?? 85}"></label>`}
      <label>间隔（分钟）<input name="interval" type="number" min="1" max="1440" step="1" required value="${a.interval ?? 15}"></label>
    ${wallet ? "" : "</div>"}
    <label class="check switch"><span>定时检查<small>开启后，「立即同步」也会按规则领取。关闭后不自动签到或领取任务。</small></span><input name="enabled" type="checkbox" ${checked(a.enabled ?? true)}></label>
    <section class="claim-options" aria-labelledby="claim-title">
      <div><h3 id="claim-title">自动领取</h3>
      <small>优先签到，再按每日、每月、悬赏顺序领取。每领一笔都会重新检查任务状态。</small></div>
      <label class="check switch"><span>自动领取每日任务</span><input name="auto_daily" type="checkbox" ${checked(a.auto_daily)}></label>
      <label class="check switch checkin"><span>同时允许签到领取<small>需开启每日任务，领取时会完成签到</small></span><input name="auto_checkin" type="checkbox" ${checked(a.auto_checkin)}></label>
      <label class="check switch"><span>自动领取每月任务</span><input name="auto_monthly" type="checkbox" ${checked(a.auto_monthly)}></label>
      <label class="check switch"><span>自动领取悬赏任务<small>悬赏可分次发放，每轮每项最多领取一次</small></span><input name="auto_invite" type="checkbox" ${checked(a.auto_invite)}></label>
    </section>`;
}
function credentials(saved = false) {
  const reveal = saved
    ? ""
    : `<button type="button" data-do="reveal" aria-controls="ustc-password" aria-pressed="false" aria-label="显示本次输入" title="显示本次输入">${icon("eye")}</button>`;
  return `<div class="secret-entry">
      <label for="ustc-password">统一认证密码</label>
      <small>${saved ? "已保存的密码无法查看，填写新密码将替换旧密码。" : "仅输入时可查看，提交后无法回显。"}</small>
      <input id="ustc-password" name="password" type="password" required maxlength="256" autocomplete="new-password" spellcheck="false" autocapitalize="none" placeholder="${saved ? "请输入新密码" : "请输入统一身份认证密码"}">
      ${reveal}
    </div>
    <label class="check"><input name="remember" type="checkbox" checked>加密保存密码，登录过期时自动续登</label>`;
}
function showEntry(visible) {
  const input = $("#ustc-password");
  const button = dialog.querySelector('[data-do="reveal"]');
  if (!input) return;
  input.type = visible && button ? "text" : "password";
  if (button) {
    button.setAttribute("aria-pressed", String(visible));
    button.title = visible ? "隐藏本次输入" : "显示本次输入";
    button.setAttribute("aria-label", button.title);
    button.innerHTML = icon(visible ? "hidden" : "eye");
  }
}
function clearSecrets() {
  showEntry(false);
  for (const field of dialog.querySelectorAll('input[name="password"], input[name="pin"]')) {
    field.value = "";
  }
}
function settings(form, previous = {}) {
  return {
    label: form.get("label").trim(),
    threshold: form.has("threshold") ? Number(form.get("threshold")) : previous.threshold ?? 85,
    interval: Number(form.get("interval")),
    enabled: form.has("enabled"),
    auto_daily: form.has("auto_daily"),
    auto_monthly: form.has("auto_monthly"),
    auto_invite: form.has("auto_invite"),
    follow_site: form.has("threshold") ? form.has("follow_site") : previous.follow_site ?? true,
    auto_checkin: form.has("auto_checkin"),
  };
}
function modal(title, contents, button, callback) {
  dialog.innerHTML = `<form><div class="between"><h2 id="modalTitle">${h(title)}</h2>
    <button class="icon" type="button" data-do="cancel" aria-label="关闭">${icon("close")}</button></div>
    <div class="content">${contents}</div><p class="error" role="alert"></p>
    <footer><button type="button" data-do="cancel">取消</button><button class="primary">${h(button)}</button></footer></form>`;
  if (!dialog.open) dialog.showModal();
  dialog.scrollTop = 0;
  const form = dialog.querySelector("form");
  form.onsubmit = (e) => {
    e.preventDefault();
    if (sending) return;
    const data = new FormData(form);
    clearSecrets();
    callback(data);
  };
  form.querySelector("input:not([type=checkbox])")?.focus();
}
let countdown;
function otp(a) {
  clearInterval(countdown);
  let wait = a.sms_wait || 0;
  modal(
    "短信验证",
    `<p>${h(a.username)} · 中国科大统一身份认证<br>请手动获取验证码，输入后提交。验证码不会保存。</p>
    <div class="credentials">
      <input name="pin" autocomplete="one-time-code" aria-label="短信验证码" placeholder="短信验证码" inputmode="numeric" pattern="[0-9]{4,10}" maxlength="10" required>
      <button type="button" class="outline" data-do="sms">获取验证码</button>
    </div>
    <label class="check"><input name="trust" type="checkbox">在统一认证中心信任此设备，减少后续短信验证</label>
    <small>${h(a.message)}。如验证超时，请重新同步。</small>`,
    "验证并登录",
    (f) => act("verify", { pin: f.get("pin"), trust: f.has("trust") }),
  );
  function refresh() {
    const btn = dialog.querySelector('[data-do="sms"]');
    if (!btn || !dialog.open) {
      clearInterval(countdown);
      return;
    }
    btn.disabled = wait > 0 || sending;
    btn.textContent = wait > 0 ? wait-- + " 秒" : "获取验证码";
  }
  countdown = setInterval(refresh, 1000);
  refresh();
}
async function act(action, body = {}, method = "POST") {
  if (sending) return;
  sending = true;
  lastFetch++;
  const path = "accounts" + (action === "add" ? "" : "/" + aid + (action ? "/" + action : ""));
  const button = dialog.querySelector("footer .primary");
  const text = button?.textContent;
  if (dialog.open && button) {
    button.disabled = true;
    button.textContent = "处理中…";
  }
  render();
  try {
    const a = await api(path, body, method);
    dialog.close();
    if (method === "DELETE") {
      accounts = accounts.filter((x) => x.id !== aid);
      aid = accounts[0]?.id || "";
      toast("账号已移除");
    } else {
      const index = accounts.findIndex((x) => x.id === a.id);
      if (index === -1) accounts.push(a);
      else accounts[index] = a;
      aid = a.id;
      if (a.state === "otp") otp(a);
      else if (method === "PUT") toast("设置已保存");
      else if (action === "forget") toast("已移除保存的密码");
      else toast(a.message);
    }
  } catch (e) {
    if (dialog.open) dialog.querySelector(".error").textContent = e.message;
    else toast(e.message);
  } finally {
    sending = false;
    if (button) {
      button.disabled = false;
      button.textContent = text;
    }
    render();
  }
}
dialog.addEventListener("cancel", (e) => {
  if (sending) e.preventDefault();
  else clearSecrets();
});
dialog.addEventListener("close", () => {
  if (!dialog.open) dialog.replaceChildren();
});
document.addEventListener("visibilitychange", () => {
  if (document.hidden) showEntry(false);
});
document.addEventListener("click", (e) => {
  const el = e.target.closest("button[data-do]");
  if (!el || sending) return;
  const { do: action, value } = el.dataset,
    a = current();
  switch (action) {
    case "reveal":
      showEntry(el.getAttribute("aria-pressed") !== "true");
      break;
    case "cancel":
      clearSecrets();
      dialog.close();
      break;
    case "retry":
      load();
      break;
    case "select":
      aid = value;
      category = "all";
      render();
      break;
    case "filter":
      category = value;
      render();
      break;
    case "tab":
      if (!loaded) return;
      tab = value;
      render();
      break;
    case "add":
      modal(
        "添加科大账号",
        `<label>学工号 / GID<input name="username" required pattern="[a-zA-Z0-9._\\-]{3,64}" placeholder="请输入科大账号" autocomplete="off" maxlength="64"></label>
        ${credentials()}${options()}`,
        "登录并添加",
        (f) => {
          category = "all";
          tab = "board";
          act("add", {
            ...settings(f),
            username: f.get("username").trim(),
            password: f.get("password"),
            remember: f.has("remember"),
          });
        },
      );
      break;
    case "settings":
      modal(
        "账号设置",
        `<p>${h(a.username)} · ${a.has_password ? "已加密保存密码" : "未保存密码"}</p>${options(a)}
        <div class="divider"><button class="link" type="button" data-do="login">更新密码</button>
        ${a.has_password ? '<button type="button" class="link" data-do="forget">不再保存密码</button>' : ""}
        <button class="link danger" type="button" data-do="remove">移除账号</button></div>`,
        "保存设置",
        (f) => act("", settings(f, a), "PUT"),
      );
      break;
    case "forget":
      act("forget");
      break;
    case "login":
      modal(
        "重新登录",
        `<p>${h(a.username)} · 有效会话会继续使用，新密码将在下次认证时生效。</p>${credentials(a.has_password)}`,
        "保存并同步",
        (f) => act("login", { password: f.get("password"), remember: f.has("remember") }),
      );
      break;
    case "remove":
      modal(
        "移除账号",
        `<p>将从助手中删除 ${h(a.username)} 的登录会话、凭据和操作记录。不会注销科大账号。</p>`,
        "确认移除",
        () => act("", {}, "DELETE"),
      );
      break;
    case "sync":
      if (a.state === "otp" && a.expires_in > 0) otp(a);
      else if (a.state === "login" && !a.has_password)
        document.querySelector('[data-do="login"]')?.click();
      else act("sync");
      break;
    case "sms":
      act("sms");
      break;
    case "otp":
      otp(a);
      break;
    case "claim-initial": {
      const grant = a.snapshot?.initial;
      if (!grant?.can_claim) return;
      modal(
        "确认领取首次额度",
        `<p>${h(a.username)} · 首次额度 <span class="reward">+${number(grant.amount)}</span></p>
        <p>本次只领取首次额度。领取后会重新核对使用率，任务奖励仍需达到官网门槛才能领取。</p>`,
        "确认领取",
        () => act("claim-initial"),
      );
      break;
    }
    case "claim": {
      const t = a.snapshot.tasks.find((x) => x.id === value);
      if (!t || !t.can_claim) return;
      modal(
        "确认领取",
        `<p>${h(a.username)} · ${cats[t.category]}任务</p><h3>${h(t.title)}　<span class="reward">${h(t.amount)}</span></h3>
        <p>${t.id === "checkin" ? "此操作将同时完成今日签到。" : t.category === "invite" ? "悬赏可能分次发放，本次实际额度以官网为准。" : ""}${a.snapshot.wallet ? "积分领取后可能先进入待发放队列，满足官网续领条件后按顺序到账。" : "提交前会重新检查任务和实际用量。领取后，额度使用率可能下降，影响其他任务的领取。"}</p>`,
        "确认领取",
        () => act("claim", { task: t.id, period: t.period }),
      );
      break;
    }
  }
});
load();
setInterval(() => {
  if (!document.hidden && !sending && !dialog.open) load(true);
}, 12000);
