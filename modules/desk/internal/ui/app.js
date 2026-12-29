import { api, esc, notice, stamp } from "./skin.js";
const root = document.documentElement;
const phone = matchMedia("(max-width:768px)");
let MOBILE = phone.matches;
const $ = (s, r = document) => r.querySelector(s),
  $$ = (s, r = document) => [...r.querySelectorAll(s)];
const desk = $("#desk"),
  frame = $("#frame"),
  scrim = $("#scrim"),
  tl = $("#tl"),
  ta = $("#ta");
const ic = (n, c = "") => `<svg class="i ${c}" aria-hidden="true"><use href="#i-${n}"/></svg>`;
const CH = {
  email: { icon: "mail", cls: "em", label: "Email", jump: "Open original email" },
  dm: { icon: "discord", cls: "dc", label: "Discord DM", jump: "Open Discord DM" },
  forum: { icon: "forum", cls: "dc", label: "Discord forum thread", jump: "Open Discord thread" },
};
const ST = { open: "Open", waiting: "Waiting", snoozed: "Snoozed", closed: "Closed" };
const HUES = ["blue", "purple", "peach", "green", "rose", "cyan", "gold"];
const hash = (s) => [...s].reduce((a, c) => (a * 31 + c.charCodeAt(0)) >>> 0, 7);
const initials = (n) =>
  n
    .split(/[\s._]+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((p) => p[0])
    .join("")
    .toUpperCase();
const av = (name, ch, cls = "") =>
  `<span class="av ${cls}" style="--c:var(--hue-${HUES[hash(name) % HUES.length]})" aria-hidden="true">${esc(initials(name))}${ch ? `<i class="chb ${CH[ch].cls}">${ic(CH[ch].icon)}</i>` : ""}</span>`;
const S = { status: "open", channel: "all", tag: "", q: "", sel: "", mode: "reply", pop: null };
const drafts = new Map(),
  translations = new Map(),
  summaries = new Map();
let rules = [],
  CANNED = [],
  aiProviders = [],
  settings,
  sources,
  current,
  page,
  listVersion = 0,
  detailVersion = 0;
const channel = (c) => (c.channel === "email" ? "email" : c.channel_meta?.discord_is_dm ? "dm" : "forum");
const path = () => "conversations/" + encodeURIComponent(S.sel);
const first = (s) => s.split(/[ .@]/)[0];
const ticketId = (c) => (c?.ticket_number ? (settings?.auto_reply?.ticket_prefix || "#") + c.ticket_number : "");

function relative(value) {
  const minutes = Math.floor((Date.now() - Date.parse(value)) / 60000);
  return minutes < 1
    ? "now"
    : minutes < 60
      ? minutes + "m"
      : minutes < 1440
        ? Math.floor(minutes / 60) + "h"
        : new Date(value).toLocaleDateString();
}
function row(c) {
  const tags = c.tags || [];
  const meta = c.channel_meta || {};
  return {
    ...c,
    tags,
    channel_meta: meta,
    ch: channel(c),
    tid: ticketId(c),
    title: c.subject || "(No subject)",
    contact: c.contact_id,
    via: meta.mail_account_addr || "Mail",
    time: relative(c.last_message_at),
    until: c.snoozed_until ? stamp(c.snoozed_until) : "",
    snippet: c.last_message_preview,
    unread: c.unread_count,
    spam: c.channel !== "email" || tags.includes("spam"),
  };
}
function tagChip(t, remove = false) {
  return `<span class="tg"><i style="--c:var(--hue-${HUES[hash(t) % HUES.length]})"></i>${esc(t)}${remove ? `<button data-act="tag-rm" data-v="${esc(t)}" aria-label="Remove tag">${ic("x")}</button>` : ""}</span>`;
}
function statusBd(c) {
  if (c.tags.includes("spam")) return `<span class="bd dg">${ic("ban")}Spam · muted</span>`;
  if (c.status === "open") return `<span class="bd ok">Open</span>`;
  if (c.status === "waiting") return `<span class="bd wt">${ic("hourglass")}Waiting on customer</span>`;
  if (c.status === "snoozed") return `<span class="bd wn">${ic("alarm")}Snoozed · ${esc(c.until)}</span>`;
  return `<span class="bd">${ic("done")}Closed</span>`;
}
const chShort = (c) => (c.ch === "email" ? esc(c.via.split("@")[0] + "@") : c.ch === "dm" ? "DM" : "Thread");
function openPop(id, anchor, opt = {}) {
  closePop();
  const p = $("#" + id);
  p.hidden = false;
  S.pop = p;
  S.anchor = anchor || null;
  const modal = p.classList.contains("modal");
  if (!MOBILE && !modal && anchor) {
    const f = frame.getBoundingClientRect(),
      a = anchor.getBoundingClientRect(),
      w = p.offsetWidth,
      h = p.offsetHeight;
    let left = (opt.right ? a.right - w : a.left) - f.left,
      top = a.bottom - f.top + 6;
    if (opt.up || top + h > f.height - 8) top = a.top - f.top - h - 6;
    p.style.left = Math.max(8, Math.min(left, f.width - w - 8)) + "px";
    p.style.top = Math.max(8, top) + "px";
  }
  syncScrim();
}
function closePop() {
  if (S.pop) {
    S.pop.hidden = true;
    S.pop = null;
    S.anchor = null;
    S.slash = false;
    syncScrim();
  }
}
const sheetOpen = () => root.dataset.side === "sheet" && root.dataset.sideopen === "true";
function syncScrim() {
  const over = !!S.pop && (MOBILE || S.pop.classList.contains("modal"));
  scrim.hidden = !(over || sheetOpen());
  scrim.classList.toggle("over", over);
}
function setSide(open) {
  root.dataset.sideopen = open;
  syncScrim();
}
const mq = matchMedia("(min-width:1240px)");
function fitSide() {
  root.dataset.side = MOBILE || !mq.matches ? "sheet" : "dock";
  setSide(root.dataset.side === "dock");
}
mq.addEventListener("change", fitSide);
function layout() {
  MOBILE = phone.matches;
  root.dataset.layout = MOBILE ? "mobile" : "desktop";
  closePop();
  fitSide();
}
phone.addEventListener("change", layout);
layout();
function safe(fn) {
  return async (...args) => {
    try {
      await fn(...args);
    } catch (e) {
      notice(e.message, true);
    }
  };
}
function debounce(fn, ms = 220) {
  let t;
  return (...args) => {
    clearTimeout(t);
    t = setTimeout(safe(fn), ms, ...args);
  };
}
function watched() {
  return rules.filter((r) => r.enabled && ["email_mailbox", "email_label", "email_alias"].includes(r.kind));
}
async function loadList(more = false) {
  const version = ++listVersion;
  const query = new URLSearchParams({
    status: S.status,
    channel: S.channel === "all" ? "" : S.channel,
    tag: S.tag,
    q: S.q,
    limit: 60,
    offset: more ? page.conversations.length : 0,
  });
  const next = await api("conversations?" + query);
  if (version !== listVersion) return;
  if (more) next.conversations = (page?.conversations || []).concat(next.conversations || []);
  page = { counts: next?.counts || {}, conversations: next?.conversations || [] };
  renderList();
}
function renderList() {
  const cnt = (s) => page.counts[s] || 0;
  $("#stabs").innerHTML = Object.keys(ST)
    .map(
      (s) =>
        `<button class="stab" role="tab" data-act="status" data-v="${s}" aria-selected="${S.status === s}">${ST[s]}<span class="n ${s === "open" ? "un" : ""}">${cnt(s)}</span></button>`,
    )
    .join("");
  $("#chips").innerHTML =
    [
      ["all", "All", ""],
      ["email", "Email", "mail"],
      ["discord", "Discord", "discord"],
    ]
      .map(
        ([v, l, i]) =>
          `<button class="chip" data-act="chan" data-v="${v}" aria-pressed="${S.channel === v}">${i ? ic(i) : ""}${l}</button>`,
      )
      .join("") +
    `<span class="grow"></span><button class="chip" data-act="tagmenu" aria-pressed="${!!S.tag}" aria-haspopup="menu">${ic("tag")}${S.tag ? esc(S.tag) : "Tag"}${ic("down")}</button>`;
  const rows = (page?.conversations || []).map(row);
  $("#rows").innerHTML =
    rows
      .map((c) => {
        const ct = { name: c.display_name },
          ch = CH[c.ch];
        return `<div class="cr${c.id === S.sel ? " sel" : ""}${c.unread ? " un" : ""}" role="option" tabindex="0" data-act="open" data-id="${c.id}" aria-selected="${c.id === S.sel}">
      ${av(ct.name, c.ch)}
      <div class="cb">
        <div class="r1"><span class="nm">${esc(ct.name)}</span><time>${c.time}</time></div>
        <div class="r2">${c.tid ? `<span class="tk">${esc(c.tid)}</span>` : ""}${esc(c.title)}</div>
        <div class="r3"><span class="sn">${esc(c.snippet)}</span>${c.unread ? `<span class="cnt" aria-label="${c.unread} unread">${c.unread}</span>` : ""}</div>
        <div class="r4"><span class="bd ${ch.cls}" title="${ch.label}">${ic(ch.icon)}${chShort(c)}</span>${c.status === "snoozed" ? `<span class="bd wn">${ic("alarm")}${esc(c.until)}</span>` : ""}${c.tags.map((t) => tagChip(t)).join("")}</div>
      </div></div>`;
      })
      .join("") ||
    `<div class="lempty">${ic("inbox")}${!watched().length ? 'Choose watched mailboxes, aliases or labels in Settings before importing email.<button class="btn sm" data-act="view" data-v="settings">Set up intake</button>' : 'No matching conversations.<button class="btn sm" data-act="clear">Clear filters</button>'}</div>`;
  if (cnt(S.status) > rows.length)
    $("#rows").insertAdjacentHTML(
      "beforeend",
      '<button class="btn block" data-act="more-rows">Load more</button>',
    );
}
function actions(c, sheet) {
  const b = (act, icon, label, cls = "", extra = "") =>
    sheet
      ? `<button class="mi ${cls === "dg" ? "dg" : ""}" role="menuitem" data-act="${act}" ${extra}>${ic(icon)}${label}</button>`
      : `<button class="btn sm ab ${cls === "dg" ? "tone" : cls === "ok" ? "tone" : ""}" ${cls === "dg" ? 'style="--c:var(--danger)"' : ""} data-act="${act}" ${extra}>${ic(icon)}${label}${act === "snoozemenu" && !sheet ? ic("down") : ""}</button>`;
  let h = "";
  if (c.status !== "open")
    h += b("setstatus", "undo", c.status === "snoozed" ? "Unsnooze" : "Reopen", "", 'data-v="open"');
  if (c.status === "open")
    h += b("setstatus", "hourglass", "Wait", "", 'data-v="waiting" title="Waiting on customer"');
  if (c.status !== "closed")
    h +=
      b("snoozemenu", "alarm", sheet ? "Snooze…" : "Snooze", "", 'aria-haspopup="menu"') +
      b("setstatus", "done", "Close", "ok", 'data-v="closed"');
  if (!c.spam)
    h +=
      (sheet ? "<hr>" : '<span class="sep"></span>') +
      b("spam", "ban", "Mark Spam &amp; Mute", "dg", 'title="Close, tag as spam and block this sender"');
  return h;
}
function fileChip(f, i) {
  const pending = i !== undefined;
  const url = pending ? "" : "../attachments/" + encodeURIComponent(f.id);
  const img = !pending && /^image\/(png|jpeg|gif|webp)$/.test(f.content_type);
  const tag = pending ? "span" : "a";
  return `<${tag} class="att" ${pending ? "" : 'href="' + url + '" target="_blank" rel="noopener"'}>${img ? `<img loading="lazy" src="${url}" alt="">` : ic("file")}<span class="ell">${esc(f.filename || f.name)}</span><small>${Math.ceil((f.size_bytes || f.size) / 1024)} KB</small>${pending ? `<button data-act="att-rm" data-v="${i}" aria-label="Remove file">${ic("x")}</button>` : ic("dl")}</${tag}>`;
}
function bubble(m) {
  const name = esc(m.sender_name),
    when = stamp(m.created_at),
    body = `<pre>${esc(m.body_text)}</pre><div class="atts">${(m.attachments || []).map((f) => fileChip(f)).join("")}</div>`;
  if (m.direction === "note")
    return `<article class="msg note"><div class="col"><div class="bub"><header>${ic("lock")}<span class="bd wn">Internal note · never sent to customer</span><span class="grow"></span>${when}</header>${body}</div></div></article>`;
  const inbound = m.direction === "inbound",
    auto = !inbound && !!m.channel_meta?.auto_reply,
    tr = translations.get(m.id);
  const quoted = inbound && m.channel === "email" && m.body_raw !== m.body_text;
  return `<article class="msg ${inbound ? "in" : "out"}">${inbound ? av(m.sender_name, null, "sm") : ""}<div class="col"><div class="meta"><b>${name}</b>${auto ? `<span class="bd in">${ic("bot")}Auto-reply</span>` : ""}<span>${when}</span></div>
 <div class="bub">${body}
 ${tr ? `<div class="trn"><header>${ic("lang")}${esc(tr.detected_lang)} → ${esc(tr.target_lang)} · AI</header><pre>${esc(tr.translated_text)}</pre></div>` : ""}
 ${quoted ? `<details class="quoted"><summary>${ic("right")}Show quoted / original</summary><pre class="orig">${esc(m.body_raw)}</pre></details>` : ""}</div>
 <div class="foot">${inbound ? `<button class="lnk ai" data-act="translate" data-id="${esc(m.id)}">${ic("lang")}${tr ? "Hide translation" : "Translate EN ↔ DE"}</button>` : `<span class="dlv">${ic("checks")} ${auto ? "Auto-sent" : "Sent"} via ${esc(m.channel)}</span>`}</div></div></article>`;
}
function timeline(scroll) {
  const pos = tl.scrollTop,
    bottom = tl.scrollHeight - pos - tl.clientHeight < 70;
  const summary = summaries.get(S.sel);
  let day = "";
  tl.innerHTML =
    (summary
      ? `<details class="sum" open><summary>${ic("sparkles")}<b>AI summary</b><span class="bd ai">On demand</span>${ic("down")}</summary><pre>${esc(summary)}</pre><footer><button class="lnk" data-act="sum-x">Dismiss</button></footer></details>`
      : "") +
    current.messages
      .map((m) => {
        const date = new Date(m.created_at).toLocaleDateString(undefined, { dateStyle: "long" });
        const divider = date !== day ? `<div class="day">${date}</div>` : "";
        day = date;
        return divider + bubble(m);
      })
      .join("") +
    `<button class="jump" id="jump" data-act="latest" hidden>${ic("down")}Jump to latest</button>`;
  tl.scrollTop = scroll === "top" ? 0 : scroll === "bottom" || bottom ? tl.scrollHeight : pos;
  updJump();
}
const updJump = () => {
  const j = $("#jump");
  if (j) j.hidden = tl.scrollHeight - tl.scrollTop - tl.clientHeight < 90;
};
tl.addEventListener("scroll", updJump, { passive: true });
function renderDetail(scroll) {
  const c = row(current.conversation),
    ct = current.contact,
    ch = CH[c.ch],
    meta = c.channel_meta;
  const url =
    c.ch === "email"
      ? "/m/core.mail/ui/?item=" + encodeURIComponent(meta.mail_last_msg_id)
      : meta.discord_jump_url;
  const who = esc(
    c.ch === "email" ? meta.mail_account_addr : c.ch === "dm" ? "Direct message" : "Discord thread",
  );
  $("#welcome").hidden = true;
  $("#chead").innerHTML =
    `<button class="btn icon back" data-act="back" aria-label="Back to conversations">${ic("left")}</button>
    <span class="chtile ${ch.cls}" title="${ch.label}">${ic(ch.icon)}</span>
    <div class="ht"><h1 title="${esc(c.title)}">${esc(c.title)}</h1>
      <div class="hs">${c.tid ? `<button class="bd mono tkbtn" data-act="copy-ticket" data-v="${esc(c.tid)}" title="Copy ticket ID">${esc(c.tid)}</button>` : ""}${statusBd(c)}<span class="bd chbd ${ch.cls}">${ic(ch.icon)}${ch.label}</span><span class="who">${esc(ct.display_name)} · ${who}</span><a class="jl" href="${esc(url)}" target="_blank" rel="noopener">${ic("ext")}${ch.jump}</a></div></div>
    <div class="hact">${actions(c)}<button class="btn icon" data-act="side" aria-label="Contact and context" title="Contact &amp; context">${ic("user")}</button><button class="btn icon moreb" data-act="more" aria-label="Conversation actions" aria-haspopup="menu">${ic("more")}</button></div>`;
  timeline(scroll);
  renderSide();
  syncComposer();
}
function renderSide() {
  const p = current.contact,
    c = current.conversation,
    past = current.past_conversations;
  const editing = $("#side").dataset.dirty === p.id;
  const notes = editing ? $("#cnotes").value : p.notes,
    name = editing ? $("#cname").value : p.display_name;
  $("#side").innerHTML =
    `<div class="shd"><h2 class="grow">Contact &amp; context</h2><button class="btn icon" data-act="side" aria-label="Close">${ic("x")}</button></div>
 <section class="sec"><div class="row">${av(name, null, "lg")}<input id="cname" aria-label="Display name" value="${esc(name)}"></div>
 <span class="label">Linked identities</span>
 ${current.identities.map((i) => `<div class="idr"><span class="bd ${i.channel === "email" ? "em" : "dc"}">${ic(i.channel === "email" ? "mail" : "discord")}${esc(i.channel)}</span><span class="mono ell" title="${esc(i.external_id)}">${esc(i.display_handle)}</span></div>`).join("")}
 <div class="row"><button class="btn sm" data-act="link">${ic("plus")}Link</button><button class="btn sm grow" data-act="merge">${ic("merge")}Merge contact</button></div>
 <dl class="facts"><dt>First contact</dt><dd>${new Date(p.created_at).toLocaleDateString()}</dd><dt>Conversations</dt><dd>${past.length + 1} · all channels</dd></dl></section>
 <section class="sec"><span class="label">Contact notes · private</span><textarea id="cnotes" aria-label="Private notes">${esc(notes)}</textarea><button class="btn sm" data-act="save-contact">Save profile</button></section>
 <section class="sec"><span class="label">Conversation tags</span><div class="tags">${c.tags.map((t) => tagChip(t, true)).join("")}<input class="taginp" id="taginp" placeholder="+ Tag" aria-label="Add tag with Enter"></div></section>
 <section class="sec"><span class="label">Past conversations</span><div class="past">${past.map((p) => `<button class="pr" data-act="open" data-id="${esc(p.id)}"><span class="pi ${CH[channel(p)].cls}">${ic(CH[channel(p)].icon)}</span><span class="pt">${ticketId(p) ? `<span class="tk">${esc(ticketId(p))}</span>` : ""}${esc(p.subject)}</span><span class="bd">${ST[p.status]}</span><small>${CH[channel(p)].label} · ${relative(p.last_message_at)}</small></button>`).join("") || "<small>No earlier conversations</small>"}</div></section>`;
}
function draft() {
  const k = S.sel + ":" + S.mode;
  if (!drafts.has(k)) drafts.set(k, { text: "", files: [], ai: false });
  return drafts.get(k);
}
function syncComposer() {
  const c = row(current.conversation),
    ct = { name: current.contact.display_name },
    note = S.mode === "note",
    BOT = "the bot";
  const cc = c.channel_meta.cc || [];
  desk.dataset.mode = S.mode;
  $$("[data-act=mode]").forEach((b) => b.setAttribute("aria-pressed", b.dataset.v === S.mode));
  $("#route").innerHTML = note
    ? `${ic("lock")}<span class="ell"><b>Internal note</b> — only your team sees this. It is never sent to ${esc(first(ct.name))}.</span>`
    : `${ic(CH[c.ch].icon)}<span class="ell">Reply goes to <b>${esc(c.ch === "email" ? c.channel_meta.reply_to : ct.name)}</b> ${c.ch === "email" ? 'via <span class="mono">' + esc(c.via) + "</span>" : c.ch === "dm" ? "as a Discord DM from " + BOT : 'in the Discord <span class="mono">#support</span> thread as ' + BOT}</span>`;
  if (!note && cc.length) {
    const recipients = document.createElement("span");
    recipients.className = "cc-list";
    recipients.textContent = "Cc · " + cc.join(", ");
    $("#route").append(recipients);
  }
  ta.placeholder = note
    ? "Write an internal note for your team…"
    : MOBILE
      ? "Write a reply…"
      : "Write a reply…  type / for canned responses";
  $("#sendlbl").textContent = note ? "Add Internal Note" : MOBILE ? "Send" : "Send Reply";
  $("#send").firstElementChild.firstElementChild.setAttribute("href", note ? "#i-lock" : "#i-send");
  const d = draft();
  if (ta.value !== d.text) ta.value = d.text;
  $("#pend").innerHTML = d.files.map(fileChip).join("");
  $("#aimark").hidden = !d.ai;
  $("#send").disabled = !!d.sending;
  $("#ai-inst").placeholder = "Tell the AI what the reply should say…";
  autogrow();
}
function autogrow() {
  ta.style.height = "auto";
  ta.style.height = Math.min(ta.scrollHeight, MOBILE ? 132 : 200) + "px";
}
function renderCanned(filter = "") {
  const f = filter.toLowerCase(),
    list = CANNED.filter((c) => !f || c.k.includes(f) || c.t.toLowerCase().includes(f.replace("/", "")));
  $("#pop-canned").innerHTML =
    `<h3>Canned responses</h3>` +
    (list.length
      ? list
          .map(
            (c, i) =>
              `<button class="cn${i === 0 ? " act" : ""}" data-act="cn-pick" data-v="${esc(c.k)}"><span class="row"><span class="k">${esc(c.k)}</span><b class="ell">${esc(c.t)}</b></span><small>${esc(c.b.replace(/\s+/g, " ").slice(0, 78))}…</small></button>`,
          )
          .join("")
      : `<div class="lempty" style="padding:18px">No response matches “${esc(filter)}”.</div>`) +
    `<div class="pfoot"><span class="grow">Inserted into the composer — you still press send.</span><button class="lnk" data-act="cn-manage">${ic("gear")}Manage</button></div>`;
}

function badge(st) {
  for (const el of $$("#gateway,#gwbadge")) {
    el.classList.toggle("ok", st.state === "connected");
    el.textContent = "Discord · " + st.state + (st.user ? " · " + st.user : "");
  }
}
async function loadAIProviders() {
  try {
    aiProviders = (await api("ai/providers")).providers || [];
  } catch {
    aiProviders = [];
  }
}
async function loadSettings() {
  const [data] = await Promise.all([api("settings"), loadAIProviders()]);
  settings = data.settings;
  badge(data.discord_status);
  const prov = $(".aibar .prov");
  if (prov && settings?.ai) {
    const matched = aiProviders.find((p) => p.id === settings.ai.provider_id);
    if (matched) {
      prov.textContent = matched.name + " · " + (settings.ai.model || matched.default_model || "");
    } else if (settings.ai.provider_id) {
      prov.textContent = "Core AI · " + (settings.ai.model || "");
    } else {
      prov.textContent = "Not configured";
    }
  }
}
async function loadRules() {
  rules = (await api("intake-rules")).rules || [];
  $("#mail-count").textContent = watched().length + " email sources";
}
async function loadCanned() {
  CANNED = ((await api("canned-responses")).responses || []).map((c) => ({
    id: c.id,
    k: c.shortcut,
    t: c.title,
    b: c.body,
  }));
  $("#cannedtbl").innerHTML = CANNED.map(
    (c) =>
      `<div class="trw"><code>${esc(c.k)}</code><b>${esc(c.t)}</b><span class="ell">${esc(c.b)}</span><div class="acts"><button class="btn icon" data-act="cn-new" data-id="${esc(c.id)}" aria-label="Edit">${ic("edit")}</button><button class="btn icon" data-act="cn-delete" data-id="${esc(c.id)}" aria-label="Delete">${ic("trash")}</button></div></div>`,
  ).join("");
}
function parseTags(str) {
  return String(str || "")
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}
function suggestEmailTags(addr) {
  const m = String(addr || "").toLowerCase().trim().match(/^([^+@]+)(?:\+[^@]*)?@([^@\s]+)$/);
  if (!m) return [];
  const generic = new Set(["gmail", "googlemail", "outlook", "hotmail", "live", "icloud", "me", "yahoo", "proton", "protonmail", "gmx", "web", "t-online", "posteo", "mailbox"]);
  const out = [];
  const parts = m[2].split(".");
  if (parts.length >= 2 && parts[parts.length - 2].length >= 2 && !generic.has(parts[parts.length - 2]))
    out.push(parts[parts.length - 2]);
  if (m[1].length >= 2 && m[1].length <= 32) out.push(m[1]);
  return out;
}
function ruleList(kind, placeholder, withTags = false) {
  const cols = withTags ? "minmax(0,1fr) minmax(0,1fr) auto" : "minmax(0,1fr) auto";
  return `<div class="tbl" style="--cols:${cols}">${rules
    .filter((r) => r.kind === kind)
    .map(
      (r) =>
        `<div class="trw"><span>${esc(r.value)}${r.enabled ? "" : " (disabled)"}</span>${withTags ? `<input class="rtags" data-rule-kind="${kind}" data-rule-val="${esc(r.value)}" value="${esc((r.tags || []).join(", "))}" placeholder="Auto-tags (e.g. Final Factory, Legal)" aria-label="Auto-tags for ${esc(r.value)}">` : ""}<button class="btn icon" data-act="rule-delete" data-id="${esc(r.id)}" aria-label="Remove">${ic("x")}</button></div>`,
    )
    .join("")}
 <div class="trw add"><input class="rval" aria-label="${placeholder}" placeholder="${placeholder}">${withTags ? `<input class="rtags-add" aria-label="Auto-tags" placeholder="Auto-tags (comma-separated)">` : ""}<button class="btn sm" data-act="rule-add" data-v="${kind}">${ic("plus")}Add</button></div></div>`;
}
function toggle(label, act, on, attr = "") {
  return `<div class="opt"><div><b>${esc(label)}</b></div><button class="sw" role="switch" aria-label="${esc(label)}" aria-checked="${on}" data-act="${act}" ${attr}></button></div>`;
}
function source(label, kind, value, suggestAddr = "") {
  const rule = rules.find((r) => r.kind === kind && r.value === value);
  const tagVal = (rule?.tags || []).join(", ");
  const prefill = suggestAddr ? suggestEmailTags(suggestAddr).join(", ") : "";
  return `<div class="opt"><div class="grow"><b>${esc(label)}</b>${rule?.enabled ? `<div style="margin-top:6px"><input class="rtags" data-rule-kind="${kind}" data-rule-val="${esc(value)}" value="${esc(tagVal)}" placeholder="Auto-tags: ${esc(prefill || "Final Factory, Legal")}" aria-label="Auto-tags for ${esc(label)}"></div>` : ""}</div><button class="sw" role="switch" aria-label="${esc(label)}" aria-checked="${!!rule?.enabled}" data-act="source" data-id="${esc(rule?.enabled ? rule.id : "")}" data-kind="${kind}" data-v="${esc(value)}" data-suggest="${esc(prefill)}"></button></div>`;
}
function heading(icon, title, sub) {
  return `<header><span class="tile">${ic(icon)}</span><div class="grow"><h2>${title}</h2><p>${sub}</p></div></header>`;
}
function renderRules() {
  $("#mail-rules").innerHTML = `<span class="label">Watched mailboxes &amp; labels (with optional auto-tags)</span>
 ${sources ? (sources.accounts || []).map((a) => source(a.email_address, "email_mailbox", a.id, a.email_address)).join("") + (sources.labels || []).map((l) => source("Label · " + l.name, "email_label", l.name)).join("") : "<small>Mail Hub unavailable. You can still add a source manually.</small>"}
 ${ruleList("email_mailbox", "Mailbox ID or address", true) + ruleList("email_label", "Mail label", true) + ruleList("email_alias", "Watched alias · support@example.com", true)}
 <span class="label">Sender / domain blocklist</span>${ruleList("email_blocklist_sender", "Blocked address") + ruleList("email_blocklist_domain", "Blocked domain")}`;
  $("#discord-rules").innerHTML = ruleList("discord_channel", "Support channel or forum ID", true);
}
function renderSettings() {
  const d = settings.discord,
    a = settings.ai,
    ar = settings.auto_reply || {
      ticket_prefix: "#",
      email_enabled: false,
      discord_enabled: false,
      message: "",
      self_close_enabled: true,
      close_confirmation: "",
      discord_close_button: true,
    };
  $("#s-email").innerHTML =
    heading(
      "mail",
      "Email Intake &amp; Spam Protection",
      "Only new mail matching a watched account, alias or label enters Desk.",
    ) +
    `<div class="sub" id="mail-rules"></div><div class="opts">${toggle("Skip automated and no-reply senders", "sw", settings.email.filter_automated, 'id="automated"')}${toggle("Also skip spam markers in subjects", "sw", settings.email.filter_spam, 'id="spam"')}${toggle("Auto-tag from receiving address (domain + name)", "sw", !!settings.email.auto_tag_address, 'id="autotag"')}${toggle("Inherit Mail Hub labels as Desk tags", "sw", !!settings.email.inherit_mail_labels, 'id="inheritlabels"')}${toggle("Sync Desk tags back to Mail Hub labels", "sw", !!settings.email.sync_tags_to_mail, 'id="synclabels"')}</div>
 <div class="callout">${ic("shield")}Spam folders, deleted messages, automated headers, mailing lists and spam or newsletter classifications are always excluded.</div>
 <button class="btn primary" data-act="save" data-v="email">Save filters</button>
 <div class="row"><input class="grow" id="import-id" placeholder="Mail Hub message ID" aria-label="Mail Hub message ID"><button class="btn" data-act="import">Import one</button></div>`;
  $("#s-discord").innerHTML =
    heading(
      "bot",
      "Discord Bot",
      "Use the outgoing Gateway connection. Enable Message Content Intent in Discord.",
    ) +
    `<span class="bd" id="gwbadge"></span><label class="field">Bot token<input type="password" id="token" autocomplete="new-password" placeholder="${d.token_saved ? "•••••••• stored · leave blank to keep" : "Bot token"}"></label>
 <div class="opts">${toggle("Enable Discord", "sw", d.enabled, 'id="bot"')}${toggle("ModMail DMs", "sw", d.allow_dms, 'id="dm"')}${toggle("Archive and lock threads on close", "sw", d.auto_archive_on_close, 'id="lock"')}</div>
 <div class="fgrid"><label class="field"><span>Default DM tags</span><input id="dm-tags" value="${esc((d.dm_tags || []).join(", "))}" placeholder="Discord"></label><label class="field"><span>DM topic buttons (optional, comma-separated)</span><input id="dm-topics" value="${esc((d.topic_options || []).join(", "))}" placeholder="Support, Bug, Billing, Legal"></label></div>
 <label class="field"><span>DM topic question (shown with buttons when topics are set)</span><input id="dm-prompt" value="${esc(d.topic_prompt || "")}" placeholder="What can we help you with? Pick a topic below:"></label>
 <span class="label">Watched #support forums &amp; channels (with optional auto-tags)</span><div id="discord-rules"></div>
 <button class="btn primary" data-act="save" data-v="discord">Save &amp; reconnect</button>`;
  $("#s-autoreply").innerHTML =
    heading(
      "reply",
      "Auto-reply &amp; Tickets",
      "Automatically acknowledge new tickets with a Ticket ID and let customers reply directly or self-close.",
    ) +
    `<div class="fgrid"><label class="field"><span>Ticket ID prefix</span><input id="ar-prefix" class="mono" maxlength="12" value="${esc(ar.ticket_prefix || "#")}" placeholder="# or FF-"></label><label class="field"><span>Preview</span><input id="ar-preview" class="mono" readonly value="${esc((ar.ticket_prefix || "#") + "1001")}"></label></div>
 <div class="opts">${toggle("Send automatic reply on new email tickets", "sw", !!ar.email_enabled, 'id="ar-email"')}${toggle("Send automatic reply on new Discord tickets", "sw", !!ar.discord_enabled, 'id="ar-discord"')}</div>
 <label class="field"><span>Auto-reply message</span><textarea id="ar-msg" rows="6">${esc(ar.message || "")}</textarea><small>Placeholders: <code class="mono">{{ticket_id}}</code>, <code class="mono">{{ticket_number}}</code>, <code class="mono">{{first_name}}</code>, <code class="mono">{{subject}}</code></small></label>
 <div class="opts">${toggle("Allow customers to close tickets by replying (CLOSE, #1001 CLOSE, Erledigt)", "sw", !!ar.self_close_enabled, 'id="ar-selfclose"')}${toggle('Include "Close ticket" button on Discord auto-replies', "sw", !!ar.discord_close_button, 'id="ar-dcclosebtn"')}</div>
 <label class="field"><span>Close confirmation message (leave blank to close silently)</span><textarea id="ar-closemsg" rows="3">${esc(ar.close_confirmation || "")}</textarea></label>
 <div class="callout">${ic("shield")}Email auto-replies include RFC <code>Auto-Submitted: auto-replied</code> headers to prevent auto-responder loops, and never trigger on spam, newsletters, or automated senders.</div>
 <button class="btn primary" data-act="save" data-v="auto_reply">Save auto-reply settings</button>`;
  $("#ar-prefix").oninput = (e) => {
    const p = e.target.value.replace(/[^A-Za-z0-9#_-]/g, "").slice(0, 12) || "#";
    $("#ar-preview").value = p + "1001";
  };
  const selectedProv = aiProviders.find((p) => p.id === a.provider_id);
  const activeModel = a.model || selectedProv?.default_model || "";
  $("#s-ai").innerHTML =
    heading("sparkles", "AI Assist", "Summarize, translate or draft a reply on demand using a provider configured in Core → Settings → AI.") +
    `<div class="callout ai">${ic("lock")}AI never auto-replies. Review and send each draft yourself.</div>
 ${
   aiProviders.length === 0
     ? `<div class="callout">${ic("plug")}<span class="grow">No AI providers configured yet. Add Ollama, OpenAI, Claude, Gemini, or OpenRouter in Core Settings first.</span><button class="btn sm primary" data-act="open-core-ai">Open Core AI Settings</button></div>`
     : ""
 }
 <div class="fgrid">
   <label>AI Provider<select id="provider_id">
     <option value="">Select a Core AI provider…</option>
     ${aiProviders.map((p) => `<option value="${esc(p.id)}">${esc(p.name)} (${esc(p.kind)} · ${p.is_local ? "Local" : "Cloud"})</option>`).join("")}
   </select></label>
   <label>Model<input id="ai-model" list="models" value="${esc(activeModel)}" placeholder="${esc(selectedProv?.default_model || "Select or type model ID")}"></label>
 </div>
 <div class="fgrid">
   <label>Translate to<select id="lang"><option value="auto">Auto · EN ↔ DE</option><option value="en">English</option><option value="de">Deutsch</option></select></label>
   <div style="display:flex;align-items:flex-end"><button type="button" class="btn ghost" data-act="open-core-ai">${ic("gear")}Manage AI providers in Core</button></div>
 </div>
 <datalist id="models"></datalist><div class="row"><button class="btn primary" data-act="save" data-v="ai" ${aiProviders.length === 0 ? "disabled" : ""}>Save AI</button><button class="btn" data-act="models" ${aiProviders.length === 0 ? "disabled" : ""}>Load models</button><button class="btn" data-act="test" ${aiProviders.length === 0 ? "disabled" : ""}>Test connection</button></div>`;
  $("#provider_id").value = a.provider_id || "";
  $("#lang").value = a.default_translate_lang;
  $("#provider_id").onchange = () => {
    const picked = aiProviders.find((p) => p.id === $("#provider_id").value);
    if (picked?.default_model) {
      $("#ai-model").value = picked.default_model;
      $("#ai-model").placeholder = picked.default_model;
    }
    $("#models").innerHTML = "";
  };
  renderRules();
}
async function saveSettings(k) {
  const on = (id) => $("#" + id).getAttribute("aria-checked") === "true";
  const cfg = {
    email: {
      filter_automated: on("automated"),
      filter_spam: on("spam"),
      auto_tag_address: on("autotag"),
      inherit_mail_labels: on("inheritlabels"),
      sync_tags_to_mail: on("synclabels"),
    },
    discord: {
      enabled: on("bot"),
      allow_dms: on("dm"),
      auto_archive_on_close: on("lock"),
      dm_tags: parseTags($("#dm-tags").value),
      topic_prompt: $("#dm-prompt").value.trim(),
      topic_options: parseTags($("#dm-topics").value),
      token: $("#token").value,
    },
    ai: {
      provider_id: $("#provider_id")?.value || "",
      model: $("#ai-model")?.value.trim() || "",
      provider: settings.ai.provider,
      ollama_url: settings.ai.ollama_url,
      ollama_model: settings.ai.ollama_model,
      openai_base_url: settings.ai.openai_base_url,
      openai_model: settings.ai.openai_model,
      default_translate_lang: $("#lang").value,
    },
    auto_reply: {
      ticket_prefix: $("#ar-prefix").value.trim() || "#",
      email_enabled: on("ar-email"),
      discord_enabled: on("ar-discord"),
      message: $("#ar-msg").value.trim(),
      self_close_enabled: on("ar-selfclose"),
      close_confirmation: $("#ar-closemsg").value.trim(),
      discord_close_button: on("ar-dcclosebtn"),
    },
  };
  const changed =
    k === "discord" &&
    (cfg.discord.token ||
      ["enabled", "allow_dms", "auto_archive_on_close"].some(
        (key) => cfg.discord[key] !== settings.discord[key],
      ));
  const result = await api("settings", "PUT", { [k]: cfg[k] });
  settings = result.settings;
  if (k === "discord") {
    $("#token").value = "";
    $("#token").placeholder = settings.discord.token_saved ? "•••••••• stored" : "Bot token";
    if (!changed) await api("discord/reconnect", "POST", {});
  }
  notice("Settings saved");
  await loadSettings();
}
const SETTINGS_SECTIONS = {
  email: "s-email",
  discord: "s-discord",
  autoreply: "s-autoreply",
  ai: "s-ai",
  canned: "s-canned",
};
function showSettingsSection(sec) {
  const key = SETTINGS_SECTIONS[sec] ? sec : "email";
  desk.dataset.section = key;
  for (const [k, id] of Object.entries(SETTINGS_SECTIONS)) {
    const el = $("#" + id);
    if (el) el.hidden = k !== key;
  }
  const body = $("#sbody");
  if (body) body.scrollTop = 0;
}
function openSettings(sec = "email") {
  const key = SETTINGS_SECTIONS[sec] ? sec : "email";
  if (window.parent && window.parent !== window) {
    window.parent.postMessage(
      { type: "finalcloud:navigate", path: "/settings/m/core.desk/" + key },
      location.origin,
    );
    return;
  }
  return view("settings", key);
}
async function view(v, sec) {
  closePop();
  desk.dataset.view = v;
  if (v === "settings") {
    sources = null;
    showSettingsSection(sec || desk.dataset.section || "email");
    if (settings) renderSettings();
    await Promise.all([
      loadSettings(),
      loadRules(),
      loadCanned(),
      api("mail-sources")
        .then((s) => (sources = s))
        .catch(() => {}),
    ]);
    if (settings) renderSettings();
  } else {
    desk.dataset.screen = "list";
    await refresh();
  }
}
async function openConv(id, live = false) {
  const version = ++detailVersion;
  const detail = await api("conversations/" + encodeURIComponent(id));
  if (version !== detailVersion) return;
  if (!live) {
    closePop();
    if (sheetOpen()) setSide(false);
    if (id !== S.sel) {
      S.mode = "reply";
      $("#aidraft").hidden = true;
      $("#ai-inst").value = "";
      $("#side").dataset.dirty = "";
    }
    desk.dataset.screen = "conv";
  }
  S.sel = id;
  current = detail;
  if (
    !live ||
    !$("#side").contains(document.activeElement) ||
    document.activeElement.matches("button,#taginp")
  )
    renderDetail(live ? "keep" : "bottom");
  else timeline("keep");
  renderList();
  if (
    detail.conversation.unread_count &&
    desk.dataset.view === "inbox" &&
    (!MOBILE || desk.dataset.screen === "conv")
  ) {
    await api(path(), "PATCH", { mark_read: true });
    await loadList();
  }
}
async function refresh() {
  await loadList();
  if (S.sel && (!MOBILE || desk.dataset.screen === "conv")) await openConv(S.sel, true);
}
async function patch(body) {
  await api(path(), "PATCH", body);
  await refresh();
}
async function send() {
  const d = draft(),
    id = S.sel,
    kind = S.mode;
  if (d.sending || (!d.text.trim() && !d.files.length)) return;
  d.sending = true;
  syncComposer();
  const data = new FormData();
  data.append("type", kind);
  data.append("body_text", d.text);
  const submitted = [...d.files];
  for (const f of submitted) data.append("attachments", f);
  const text = d.text;
  try {
    const res = await fetch("../" + path() + "/messages", { method: "POST", body: data });
    if (!res.ok) throw Error((await res.json()).error || "Delivery failed");
    if (d.text === text) {
      d.text = "";
      d.ai = false;
    }
    d.files = d.files.filter((file) => !submitted.includes(file));
    if (S.sel === id) await openConv(id, true);
    await loadList();
  } finally {
    d.sending = false;
    if (S.sel === id) syncComposer();
  }
}
async function mergePicker() {
  const id = current.contact.id;
  $("#pop-merge").innerHTML =
    `<div class="mhd">${ic("merge")}<h2 class="grow">Merge into ${esc(current.contact.display_name)}</h2><button class="btn icon" data-act="closepop">${ic("x")}</button></div><div class="mbd"><input id="find-contact" placeholder="Find another contact"><div id="merge-results"></div></div>`;
  openPop("pop-merge");
  const input = $("#find-contact");
  async function search() {
    const term = input.value;
    const result = await api("contacts?q=" + encodeURIComponent(term));
    if (input.value === term)
      $("#merge-results").innerHTML =
        result.contacts
          .filter((p) => p.id !== id)
          .map(
            (p) =>
              `<button class="mi" data-act="merge-confirm" data-id="${esc(p.id)}">${esc(p.display_name)}<small>${esc(p.id.slice(0, 8))}</small></button>`,
          )
          .join("") || "No matching contacts";
  }
  input.oninput = debounce(search);
  input.focus();
  await search();
}
function editCanned(id) {
  const c = CANNED.find((c) => c.id === id);
  $("#cn-k").value = c?.k || "/";
  $("#cn-t").value = c?.t || "";
  $("#cn-b").value = c?.b || "";
  S.edit = id;
  openPop("pop-cnedit");
  $("#cn-k").focus();
}
function snooze(v) {
  let t = new Date();
  if (v === "custom") t = new Date($("#snz-custom").value);
  else if (v === "hour") t = new Date(Date.now() + 3600000);
  else {
    t.setDate(t.getDate() + (v === "tomorrow" ? 1 : (8 - t.getDay()) % 7 || 7));
    t.setHours(9, 0, 0, 0);
  }
  if (!(t > Date.now())) throw Error("Choose a future time");
  return patch({ status: "snoozed", snoozed_until: t.toISOString() });
}

async function act(button) {
  const { act, v, id, kind } = button.dataset,
    selected = S.sel;
  const contact = "contacts/" + current?.contact.id;
  if (S.pop && !["canned", "closepop", "cn-save"].includes(act)) closePop();
  switch (act) {
    case "view":
      return v === "settings" ? openSettings("email") : view(v);
    case "retry-boot":
      return boot();
    case "status":
      S.status = v;
      return loadList();
    case "chan":
      S.channel = v;
      return loadList();
    case "more-rows":
      return loadList(true);
    case "tagmenu":
      $("#pop-tags").innerHTML =
        '<button class="mi" data-act="tagpick" data-v="">Any tag</button>' +
        [...new Set(page.conversations.flatMap((c) => c.tags))]
          .map((t) => `<button class="mi" data-act="tagpick" data-v="${esc(t)}">${tagChip(t)}</button>`)
          .join("") +
        '<input id="tag-filter" placeholder="Enter tag and press Enter">';
      return openPop("pop-tags", button);
    case "tagpick":
      S.tag = v;
      return loadList();
    case "clear":
      S.tag = "";
      S.q = "";
      S.channel = "all";
      return loadList();
    case "open":
      return openConv(id);
    case "back":
      desk.dataset.screen = "list";
      return loadList();
    case "side":
      return setSide(root.dataset.sideopen !== "true");
    case "more":
      $("#pop-actions").innerHTML = actions(row(current.conversation), true);
      return openPop("pop-actions", button, { right: true });
    case "snoozemenu":
      return openPop("pop-snooze", button, { right: true });
    case "snooze":
      return snooze(v);
    case "setstatus":
      return patch({ status: v });
    case "spam":
      if (confirm("Mark as spam and permanently block this sender in Desk & Mail Hub?")) {
        await api(path() + "/spam", "POST", {});
        await loadRules();
        await refresh();
      }
      return;
    case "summarize": {
      const { summary } = await api(path() + "/ai/summarize", "POST", {});
      summaries.set(selected, summary);
      if (selected === S.sel) timeline("top");
      return;
    }
    case "sum-x":
      summaries.delete(selected);
      return timeline("keep");
    case "translate": {
      const lang = settings.ai.default_translate_lang;
      if (translations.has(id)) translations.delete(id);
      else
        translations.set(
          id,
          await api("messages/" + id + "/ai/translate", "POST", lang === "auto" ? {} : { target_lang: lang }),
        );
      return timeline("keep");
    }
    case "latest":
      tl.scrollTop = tl.scrollHeight;
      return;
    case "mode":
      S.mode = v;
      syncComposer();
      ta.focus();
      return;
    case "aidraft":
      $("#aidraft").hidden = !$("#aidraft").hidden;
      button.setAttribute("aria-expanded", !$("#aidraft").hidden);
      return;
    case "gen": {
      const d = draft(),
        text = d.text;
      if (S.mode !== "reply" || (text && !confirm("Replace the current reply with a draft?"))) return;
      const result = await api(path() + "/ai/draft", "POST", {
        instruction: $("#ai-inst").value,
        language: $("#ai-lang").value,
        tone: $("#ai-tone").value.toLowerCase(),
      });
      if (d.text !== text || S.sel !== selected || S.mode !== "reply")
        return notice("Composer changed. Draft discarded.");
      d.text = result.draft;
      d.ai = true;
      syncComposer();
      ta.focus();
      return;
    }
    case "attach":
      $("#files").click();
      return;
    case "att-rm":
      draft().files.splice(Number(v), 1);
      return syncComposer();
    case "canned":
      renderCanned();
      return openPop("pop-canned", button, { up: true });
    case "cn-pick": {
      const body = CANNED.find((c) => c.k === v).b.replaceAll("{{first_name}}", () =>
        first(current.contact.display_name),
      );
      const before = ta.value.slice(0, ta.selectionStart).replace(/\/[^\s/]*$/, "");
      draft().text = before + body + ta.value.slice(ta.selectionEnd);
      syncComposer();
      ta.focus();
      ta.setSelectionRange(before.length + body.length, before.length + body.length);
      return;
    }
    case "send":
      return send();
    case "save-contact":
      await api(contact, "PATCH", { display_name: $("#cname").value, notes: $("#cnotes").value });
      $("#side").dataset.dirty = "";
      notice("Profile saved");
      return refresh();
    case "tag-rm":
      return patch({ tags: current.conversation.tags.filter((t) => t !== v) });
    case "link": {
      const x = prompt("Email address or Discord user ID");
      if (!x) return;
      await api(contact + "/identities", "POST", {
        channel: x.includes("@") ? "email" : "discord",
        external_id: x,
      });
      return refresh();
    }
    case "merge":
      return mergePicker();
    case "merge-confirm":
      if (confirm("Move all identities, notes and conversations from this contact? This cannot be undone.")) {
        await api(contact + "/merge", "POST", { source_contact_id: id });
        await refresh();
      }
      return;
    case "closepop":
      return closePop();
    case "sec":
      $$(".snav button").forEach((b) => b.classList.toggle("on", b === button));
      $("#" + v).scrollIntoView();
      return;
    case "sw":
      button.setAttribute("aria-checked", button.getAttribute("aria-checked") !== "true");
      return;
    case "source":
    case "rule-add":
    case "rule-delete":
      if (id) await api("intake-rules/" + id, "DELETE");
      else {
        const rowEl = button.closest(".trw");
        const val = kind ? v : rowEl.querySelector(".rval").value;
        let tags = [];
        if (kind) tags = parseTags(button.dataset.suggest);
        else {
          const ti = rowEl.querySelector(".rtags-add");
          tags = ti ? parseTags(ti.value) : [];
          if (!tags.length && v === "email_alias") tags = suggestEmailTags(val);
        }
        await api("intake-rules", "POST", { kind: kind || v, value: val, tags });
      }
      await loadRules();
      renderRules();
      return;
    case "copy-ticket":
      await navigator.clipboard?.writeText(v);
      return notice("Copied " + v);
    case "save":
      return saveSettings(v);
    case "import":
      await api("mail/import", "POST", { message_id: $("#import-id").value });
      return notice("Import checked against intake rules.");
    case "open-core-ai":
      if (window.parent && window.parent !== window) {
        window.parent.postMessage({ type: "finalcloud:navigate", path: "/settings/assistant" }, location.origin);
      } else {
        location.href = "/settings/assistant";
      }
      return;
    case "test":
    case "models": {
      const pid = $("#provider_id")?.value || "";
      const model = $("#ai-model")?.value.trim() || "";
      if (!pid) return notice("Select an AI provider first", true);
      const res =
        act === "test"
          ? await api("ai/test", "POST", { provider_id: pid, model })
          : await api("ai/models?provider_id=" + encodeURIComponent(pid));
      if (Array.isArray(res.models)) {
        $("#models").innerHTML = res.models.map((m) => `<option value="${esc(m)}"></option>`).join("");
      }
      if (act === "test") {
        notice((res.message || "Connected") + (res.latency_ms ? ` · ${res.latency_ms} ms` : ""), res.ok === false);
      } else {
        notice("Loaded " + (res.models?.length || 0) + " models");
      }
      return;
    }
    case "cn-manage":
      return openSettings("canned");
    case "cn-new":
      return editCanned(id);
    case "cn-delete":
      if (confirm("Delete this response?")) await api("canned-responses/" + id, "DELETE");
      return loadCanned();
    case "cn-save":
      await api("canned-responses" + (S.edit ? "/" + S.edit : ""), S.edit ? "PUT" : "POST", {
        shortcut: $("#cn-k").value,
        title: $("#cn-t").value,
        body: $("#cn-b").value,
      });
      closePop();
      return loadCanned();
  }
}
document.addEventListener(
  "click",
  safe(async (e) => {
    const b = e.target.closest("[data-act]");
    if (!b) {
      if (S.pop && !S.pop.contains(e.target)) closePop();
      else if (e.target === scrim) setSide(false);
      return;
    }
    if (b.getAttribute("aria-busy") === "true") return;
    b.setAttribute("aria-busy", "true");
    try {
      await act(b);
    } finally {
      b.removeAttribute("aria-busy");
    }
  }),
);
document.addEventListener(
  "change",
  safe(async (e) => {
    const input = e.target.closest("input.rtags");
    if (!input) return;
    await api("intake-rules", "POST", {
      kind: input.dataset.ruleKind,
      value: input.dataset.ruleVal,
      tags: parseTags(input.value),
    });
    await loadRules();
    notice("Auto-tags saved");
  }),
);
document.addEventListener(
  "keydown",
  safe(async (e) => {
    if (
      e.key === "/" &&
      !e.ctrlKey &&
      !e.metaKey &&
      !e.altKey &&
      !e.target.closest("input,textarea,select,[contenteditable]")
    ) {
      e.preventDefault();
      window.parent?.postMessage({ type: "finalcloud:open-search" }, location.origin);
      return;
    }
    if (e.key === "Escape") {
      if (S.pop) closePop();
      else if (sheetOpen()) setSide(false);
      else if (MOBILE) desk.dataset.screen = "list";
      return;
    }
    if (e.key !== "Enter" || e.isComposing) return;
    if (e.target.id === "tag-filter") {
      S.tag = e.target.value.trim();
      closePop();
      return loadList();
    }
    if (e.target.id === "taginp") {
      const tag = e.target.value.trim();
      if (tag) await patch({ tags: [...new Set([...current.conversation.tags, tag])] });
      return;
    }
    if (e.target.matches(".cr")) e.target.click();
    if (e.target === ta) {
      if (e.ctrlKey || e.metaKey) {
        e.preventDefault();
        closePop();
        await send();
      } else if (S.pop === $("#pop-canned") && $(".cn", S.pop)) {
        e.preventDefault();
        $(".cn", S.pop).click();
      }
    }
  }),
);
$("#side").addEventListener("input", (e) => {
  if (["cname", "cnotes"].includes(e.target.id)) $("#side").dataset.dirty = current.contact.id;
});
$("#files").onchange = (e) => {
  draft().files.push(...e.target.files);
  e.target.value = "";
  syncComposer();
};
ta.oninput = () => {
  draft().text = ta.value;
  autogrow();
  const match = ta.value.slice(0, ta.selectionStart).match(/(?:^|\s)(\/[^\s/]*)$/);
  if (match) {
    renderCanned(match[1]);
    openPop("pop-canned", $("#cannedbtn"), { up: true });
  } else if (S.pop === $("#pop-canned")) closePop();
};
const live = debounce(refresh, 300);
function event(name) {
  if (
    ["desk.conversation.created", "desk.message.added", "desk.conversation.updated"].includes(name) &&
    desk.dataset.view === "inbox"
  )
    live();
}
window.addEventListener("finalcloud:event", (e) => event(e.detail?.type || e.detail?.event || e.detail));
window.addEventListener("message", (e) => {
  if (e.origin !== location.origin || e.source !== window.parent) return;
  if (e.data?.type === "finalcloud:event") event(e.data.event);
  if (e.data?.type === "finalcloud:settings-section") {
    if (desk.dataset.view !== "settings") safe(view)("settings", e.data.section);
    else showSettingsSection(e.data.section);
  }
});
setInterval(
  safe(async () => {
    if (!document.hidden) badge((await api("settings")).discord_status);
  }),
  15000,
);
async function boot() {
  const results = await Promise.allSettled([loadSettings(), loadRules(), loadCanned()]);
  const params = new URLSearchParams(location.search);
  if (params.get("view") === "settings") {
    return view("settings", params.get("section") || "email");
  }
  try {
    await loadList();
  } catch (err) {
    $("#rows").innerHTML = `<div class="lempty">${ic("info")}Could not load conversations (${esc(err.message)}).<button class="btn sm" data-act="retry-boot">Retry</button></div>`;
    notice(err.message, true);
    return;
  }
  const failed = results.find((r) => r.status === "rejected");
  if (failed) notice(failed.reason?.message || "Some Desk data could not be loaded", true);
  const link = params.get("deep_link") || "";
  let id = params.get("item") || link.split("/").pop();
  if (id && link.includes("/contact/"))
    id = (await api("contacts/" + encodeURIComponent(id))).past_conversations?.[0]?.id;
  if (!id && !MOBILE) id = page.conversations[0]?.id;
  if (id) await openConv(id);
}
safe(boot)();
