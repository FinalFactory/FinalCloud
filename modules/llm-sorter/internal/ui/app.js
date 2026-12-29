import { $, api, esc, fields, notice, run, stamp } from "./skin.js";

const config = $("#config"),
  f = config.elements;
const DEFAULT_CATEGORIES = [
  { name: "package", description: "Shipping notifications, parcel tracking, deliveries" },
  { name: "invoice", description: "Bills, invoices, receipts, payment confirmations" },
  { name: "appointment", description: "Meetings, bookings, calendar invites, travel reservations" },
  { name: "security_code", description: "2FA codes, OTPs, login alerts, password resets" },
  { name: "newsletter", description: "Marketing, digests, product updates, subscriptions" },
  { name: "personal", description: "Direct messages from people, friends, family, colleagues" },
  { name: "spam", description: "Unsolicited spam, scams, phishing, prize or lottery frauds" },
  { name: "other", description: "Everything that does not fit another category" },
];

let state,
  providers = [],
  categories = [],
  savedSnapshot = "",
  revision = 0,
  activityID;

const selectedProvider = () => providers.find((p) => p.id === f.provider_id.value);

function status(s) {
  state = s;
  $("#state").textContent = s.consumer_ready ? "Listening" : "Waiting";
  $("#state").className = "badge " + (s.consumer_ready ? "accent" : "warn");
  $("#active").textContent = (s.provider_name || s.provider || "Unconfigured") + (s.model ? " · " + s.model : "");
  $("#counts").textContent = s.processed + " processed · " + s.retries + " retries";
}

function activity({ recent, summary }) {
  $("#totals").textContent = summary.total + " recent · " + summary.suspicious + " flagged";
  const id = recent[0]?.id || "empty";
  if (id === activityID) return;
  activityID = id;
  $("#recent").innerHTML =
    recent
      .map(
        (r) => `<article>
 <span class="badge ${r.suspicious ? "warn" : "accent"}">${r.suspicious ? "⚠ Suspicious" : esc(r.category)}</span>
 <div><strong>${esc(r.subject || "(No subject)")}</strong>
 <p>${esc(r.suspicious ? "Possible prompt injection. Extracted details suppressed." : r.summary)}</p>
 <div class="row">${r.labels.map((l) => `<span class="badge">${esc(l)}</span>`).join("")}</div></div>
 <small>${esc(stamp(r.created_at))}<br>${esc(r.provider)} · ${esc(r.model)} · ${r.latency_ms} ms</small>
 </article>`,
      )
      .join("") || '<p class="empty">Processed mail will appear here.</p>';
}

function invalidate() {
  revision++;
  $("#feedback").textContent = "";
  updateDirtyState();
}

function snapshot() {
  return JSON.stringify({
    provider_id: f.provider_id.value,
    model: f.model.value.trim(),
    fast: !!f.fast.checked,
    categories: categories.map((c) => ({
      name: (c.name || "").trim().toLowerCase(),
      description: (c.description || "").trim(),
    })),
  });
}

function updateDirtyState() {
  if (!savedSnapshot) return;
  $("#unsaved-hint").hidden = snapshot() === savedSnapshot;
}

function renderCategories() {
  const list = $("#cat-list");
  $("#cat-count").textContent = categories.length + " configured";
  list.innerHTML = "";
  categories.forEach((cat, idx) => {
    const row = document.createElement("div");
    row.className = "cat-row";
    const nameInput = document.createElement("input");
    nameInput.type = "text";
    nameInput.required = true;
    nameInput.spellcheck = false;
    nameInput.placeholder = "category_name";
    nameInput.maxLength = 40;
    nameInput.value = cat.name || "";
    nameInput.setAttribute("aria-label", "Category name");
    nameInput.oninput = () => {
      categories[idx].name = nameInput.value;
      updateDirtyState();
    };

    const descInput = document.createElement("input");
    descInput.type = "text";
    descInput.placeholder = "Description / hint for the AI (optional)";
    descInput.maxLength = 200;
    descInput.value = cat.description || "";
    descInput.setAttribute("aria-label", "Category description");
    descInput.oninput = () => {
      categories[idx].description = descInput.value;
      updateDirtyState();
    };

    const rm = document.createElement("button");
    rm.type = "button";
    rm.className = "cat-rm";
    rm.textContent = "×";
    rm.title = "Remove category";
    rm.setAttribute("aria-label", "Remove " + (cat.name || "category"));
    rm.disabled = categories.length <= 1;
    rm.onclick = () => {
      categories.splice(idx, 1);
      renderCategories();
      updateDirtyState();
    };

    row.append(nameInput, descInput, rm);
    list.append(row);
  });
}

function syncProviderUI(resetConsent = false) {
  const p = selectedProvider();
  const isOllama = p?.kind === "ollama";
  const isCloud = !!p && !p.is_local;
  $("#local").hidden = !isOllama;
  $("#cloud").hidden = !isCloud;
  f.consent.required = isCloud;
  if (resetConsent && isCloud) f.consent.checked = false;
  $("#models").hidden = true;
  invalidate();
}

function populateProviderSelect(selectedID) {
  const sel = f.provider_id;
  sel.innerHTML = '<option value="">Select a Core AI provider…</option>';
  for (const p of providers) {
    const opt = document.createElement("option");
    opt.value = p.id;
    opt.textContent = `${p.name} (${p.kind} · ${p.is_local ? "Local" : "Cloud"})`;
    sel.append(opt);
  }
  sel.value = selectedID || "";
  $("#no-providers").hidden = providers.length > 0;
}

function initialize(c) {
  config.reset();
  populateProviderSelect(c.provider_id || "");
  f.model.value = c.model || "";
  f.fast.checked = !!c.disable_thinking;
  f.consent.checked = !!c.privacy_warning_acknowledged;
  categories = (
    Array.isArray(c.categories) && c.categories.length
      ? c.categories
      : DEFAULT_CATEGORIES
  ).map((cat) => ({ name: cat.name || "", description: cat.description || "" }));
  renderCategories();
  syncProviderUI(false);
  savedSnapshot = snapshot();
  updateDirtyState();
  for (const el of [
    f.provider_id,
    $("#save"),
    $("#fetch"),
    $("#probe"),
    $("#test button"),
    $("#cat-add"),
    $("#cat-reset"),
    $("#cat-save"),
  ]) {
    el.disabled = false;
  }
}

config.oninput = () => invalidate();
f.provider_id.onchange = () => {
  const p = selectedProvider();
  if (p?.default_model) {
    f.model.value = p.default_model;
  }
  syncProviderUI(true);
};

$("#open-core-ai").onclick = () => {
  if (window.parent && window.parent !== window) {
    window.parent.postMessage({ type: "finalcloud:navigate", path: "/settings/assistant" }, location.origin);
  } else {
    location.href = "/settings/assistant";
  }
};

function payload() {
  const p = selectedProvider();
  const isCloud = !!p && !p.is_local;
  return {
    provider_id: f.provider_id.value,
    model: f.model.value.trim(),
    disable_thinking: p?.kind === "ollama" && f.fast.checked,
    privacy_warning_acknowledged: isCloud && f.consent.checked,
    categories: categories.map((c) => ({
      name: (c.name || "").trim().toLowerCase().replace(/\s+/g, "_"),
      description: (c.description || "").trim(),
    })),
  };
}

async function saveAll(message) {
  if (!config.reportValidity() || !$("#categories").reportValidity()) return;
  const c = await api("config", "PUT", payload());
  status(await api("status"));
  initialize(c);
  notice(message);
}

config.onsubmit = run(() => saveAll("Settings saved"));
$("#categories").onsubmit = run(() => saveAll("Categories saved"));

$("#cat-add").onclick = () => {
  categories.push({ name: "", description: "" });
  renderCategories();
  updateDirtyState();
  const inputs = $("#cat-list").querySelectorAll(".cat-row input");
  if (inputs.length >= 2) inputs[inputs.length - 2].focus();
};

$("#cat-reset").onclick = () => {
  categories = DEFAULT_CATEGORIES.map((c) => ({ ...c }));
  renderCategories();
  updateDirtyState();
};

$("#fetch").onclick = run(async () => {
  const pid = f.provider_id.value;
  if (!pid) return notice("Select an AI provider first", true);
  const el = $("#models");
  el.hidden = false;
  el.textContent = "Loading models…";
  $("#fetch").disabled = true;
  try {
    const { models } = await api("models?" + new URLSearchParams({ provider_id: pid }));
    if (pid !== f.provider_id.value) return;
    $("#model-options").innerHTML = (models || [])
      .map((m) => `<option value="${esc(m.id || m.name)}"></option>`)
      .join("");
    el.textContent = models.length ? "" : "No models reported by this provider.";
    for (const model of models.slice(0, 40)) {
      const id = model.id || model.name;
      const b = document.createElement("button");
      b.type = "button";
      b.textContent = id;
      const meta = document.createElement("small");
      meta.textContent = [
        model.family,
        model.parameter_size,
        model.size ? (model.size / 1e9).toFixed(1) + " GB" : "",
      ]
        .filter(Boolean)
        .join(" · ");
      if (meta.textContent) b.append(meta);
      b.onclick = () => {
        f.model.value = id;
        invalidate();
        f.model.focus();
      };
      el.append(b);
    }
  } catch (e) {
    el.textContent = e.message;
  } finally {
    $("#fetch").disabled = false;
  }
});

$("#probe").onclick = run(async () => {
  if (!config.reportValidity()) return;
  const out = $("#feedback"),
    seq = revision;
  $("#probe").disabled = true;
  out.className = "muted";
  out.textContent = "Connecting…";
  try {
    const r = await api("test-connection", "POST", payload());
    if (seq !== revision) return;
    out.className = r.ok ? "accent" : "warn";
    out.textContent = r.message + (r.latency_ms ? " · " + r.latency_ms + " ms" : "");
  } catch (e) {
    if (seq === revision) {
      out.textContent = e.message;
      out.className = "danger";
    }
  } finally {
    $("#probe").disabled = false;
  }
});

$("#test").onsubmit = run(async () => {
  const out = $("#result");
  out.textContent = "Classifying…";
  try {
    const r = await api("classify", "POST", fields($("#test")));
    const x = r.extracted,
      a = x.appointment;
    const rows = [
      ["Category", r.category],
      ["Labels", r.labels?.join(", ")],
      ["Summary", r.summary],
      ["Carrier / tracking", [x.carrier, x.tracking_number].filter(Boolean).join(" · ")],
      ["Invoice amount", x.invoice_amount],
      [
        "Appointment",
        a && [a.title, a.start_iso, a.location].filter(Boolean).join(" · "),
      ],
    ].filter(([, v]) => v || v === 0);
    out.innerHTML = r.possible_prompt_injection
      ? '<span class="badge warn">Possible prompt injection — extracted details suppressed.</span>'
      : `<dl>${rows.map(([k, v]) => `<dt>${esc(k)}</dt><dd>${esc(String(v))}</dd>`).join("")}</dl>`;
  } catch (e) {
    out.innerHTML = `<span class="badge danger">${esc(e.message)}</span>`;
  }
});

const refresh = () =>
  Promise.all([
    api("status").then(status),
    api("activity").then(activity),
  ]).catch(() => {});

run(async () => {
  const [st, cfg, provResp, act] = await Promise.all([
    api("status"),
    api("config"),
    api("providers").catch(() => ({ providers: [] })),
    api("activity"),
  ]);
  providers = provResp.providers || [];
  status(st);
  initialize(cfg);
  activity(act);
  setInterval(refresh, 5000);
})();
