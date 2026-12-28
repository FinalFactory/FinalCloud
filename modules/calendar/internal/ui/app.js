import { $, api, esc, settings, run, notice, fields, stamp } from "./skin.js";
const form = $("#editor form"),
  f = form.elements;
const mobileMQ = matchMedia("(max-width: 860px)");
const day = (d, n = 0) =>
  new Date(d.getFullYear(), d.getMonth(), d.getDate() + n);
const date = (d) =>
  d.toLocaleDateString(undefined, {
    weekday: "short",
    day: "numeric",
    month: "short",
    year: "numeric",
  });
const shortDay = (d) =>
  d.toLocaleDateString(undefined, {
    weekday: "short",
    day: "numeric",
    month: "short",
  });
const clock = (d) =>
  new Date(d).toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
  });
const local = (d) =>
  new Date(+d - d.getTimezoneOffset() * 60000).toISOString().slice(0, 19);
const dateOnly = (iso) => new Date(iso).toISOString().slice(0, 10);
const eventDay = (e) =>
  e.all_day
    ? new Date(dateOnly(e.start_iso) + "T00:00")
    : day(new Date(e.start_iso));
const endOfEvent = (e) =>
  e.all_day ? new Date(dateOnly(e.end_iso) + "T00:00") : new Date(e.end_iso);
const timeLabel = (e, agenda = false) =>
  e.all_day
    ? (agenda ? shortDay(eventDay(e)) + " · " : "") + "All day"
    : agenda
      ? stamp(e.start_iso)
      : clock(e.start_iso);
const calendarOf = (e) => calendars.find((c) => c.id === e.calendar_id);
const color = (c) =>
  /^#[0-9a-f]{6}$/i.test(c?.color) ? c.color : "#FF9A55";
function contrastInk(hex) {
  const m = String(hex || "").match(/^#([0-9a-f]{6})$/i);
  if (!m) return "#ffffff";
  const n = parseInt(m[1], 16);
  const r = (n >> 16) & 255,
    g = (n >> 8) & 255,
    b = n & 255;
  const lum = (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255;
  return lum > 0.6 ? "#10161c" : "#ffffff";
}
const dot = (c) => `<i class="swatch" style="background:${color(c)}"></i>`;
const hidden = new Set();
let focusDate = day(new Date()),
  mode = "Month",
  events = [],
  calendars = [],
  current,
  version = 0;

const belongs = (e, d, count = 1) =>
  !hidden.has(e.calendar_id) &&
  eventDay(e) < day(d, count) &&
  endOfEvent(e) > d;

function filters() {
  const el = $("#filters");
  if (!el) return;
  if (calendars.length <= 1) {
    el.hidden = true;
    el.innerHTML = "";
    return;
  }
  el.hidden = false;
  el.innerHTML =
    `<button type="button" aria-pressed="${hidden.size === 0}">All</button>` +
    calendars
      .map(
        (c) =>
          `<button type="button" data-id="${esc(c.id)}" aria-pressed="${!hidden.has(c.id)}">${dot(c)}${esc(c.name)}</button>`,
      )
      .join("");
  el.onclick = run((event) => {
    const b = event.target.closest("button");
    if (!b) return;
    const id = b.dataset.id;
    if (!id) hidden.clear();
    else if (hidden.has(id)) hidden.delete(id);
    else hidden.add(id);
    filters();
    return load();
  });
}

function eventCardHTML(e, includeDate = false) {
  const c = calendarOf(e);
  const sub = [timeLabel(e, includeDate), e.location, c?.name]
    .filter(Boolean)
    .join(" · ");
  return `<button type="button" class="evCard" data-event="${esc(e.id)}" style="--calendar:${color(c)}">
    <span class="evBar"></span>
    <span class="evMeta"><strong>${esc(e.title)}</strong><small>${esc(sub)}</small></span>
  </button>`;
}

function renderDayList(targetEl, d) {
  const items = events.filter((e) => belongs(e, d, 1));
  targetEl.innerHTML =
    items.map((e) => eventCardHTML(e, false)).join("") ||
    '<p class="muted" style="padding:12px 4px">No events on this day.</p>';
}

function renderAgendaPane(start, count) {
  const pane = $("#agendaPane");
  const todayMs = +day(new Date());
  const groups = [];
  for (let i = 0; i < count; i++) {
    const d = day(start, i);
    const items = events.filter((e) => belongs(e, d, 1));
    if (!items.length) continue;
    groups.push(
      `<div class="agGroup"><div class="agDayHead ${+d === todayMs ? "today" : ""}">${esc(shortDay(d))}</div>${items.map((e) => eventCardHTML(e, false)).join("")}</div>`,
    );
  }
  pane.innerHTML =
    groups.join("") ||
    '<p class="empty">No events scheduled in the next 30 days.</p>';
}

function openDaySheet(d) {
  $("#sheetCaption").textContent = date(d);
  renderDayList($("#sheetList"), d);
  $("#daySheet").showModal();
}

function draw(start, count) {
  const isAgenda = mode === "Agenda";
  const grid = $("#grid");
  const wd = $("#weekdays");
  const agPane = $("#agendaPane");
  grid.hidden = wd.hidden = isAgenda;
  agPane.hidden = !isAgenda;
  $("#todayNum").textContent = String(new Date().getDate());

  if (isAgenda) {
    renderAgendaPane(start, count);
    $("#caption").textContent = "Next 30 days";
    renderDayList($("#list"), focusDate);
    return;
  }

  wd.innerHTML = Array.from({ length: 7 }, (_, i) => {
    const lbl = day(start, i).toLocaleDateString(undefined, {
      weekday: "short",
    });
    return `<span>${esc(lbl.replace(/\.$/, ""))}</span>`;
  }).join("");

  grid.className = "calGrid " + mode.toLowerCase();
  grid.replaceChildren();
  const todayMs = +day(new Date());
  const maxPills = mode === "Week" ? 12 : mobileMQ.matches ? 4 : 5;

  for (let i = 0; i < count; i++) {
    const d = day(start, i);
    const cell = document.createElement("button");
    cell.type = "button";
    cell.className = "dayCell";
    if (mode === "Month" && d.getMonth() !== focusDate.getMonth()) {
      cell.classList.add("outside");
    }
    const items = events.filter((e) => belongs(e, d));
    cell.setAttribute("aria-pressed", String(+d === +focusDate));
    cell.setAttribute("aria-label", date(d) + " · " + items.length + " events");

    const pills = items
      .slice(0, maxPills)
      .map((e) => {
        const bg = color(calendarOf(e));
        const fg = contrastInk(bg);
        const label = e.all_day ? e.title : `${clock(e.start_iso)} ${e.title}`;
        return `<span class="evPill" data-pill="${esc(e.id)}" style="--ev-bg:${bg};--ev-fg:${fg}" title="${esc(label)}">${esc(e.title)}</span>`;
      })
      .join("");
    const extra =
      items.length > maxPills
        ? `<span class="evMore">+${items.length - maxPills}</span>`
        : "";

    cell.innerHTML = `<span class="dayNum ${+d === todayMs ? "now" : ""}">${d.getDate()}</span><div class="pillStack">${pills}${extra}</div>`;
    cell.onclick = run((ev) => {
      const pillId = ev.target.closest("[data-pill]")?.dataset.pill;
      if (pillId && !mobileMQ.matches) {
        const hit = events.find((x) => x.id === pillId);
        if (hit) return showDetail(hit);
      }
      const changeMonth =
        mode === "Month" && d.getMonth() !== focusDate.getMonth();
      focusDate = d;
      if (changeMonth) {
        return load().then(() => {
          if (mobileMQ.matches) openDaySheet(d);
        });
      }
      draw(start, count);
      if (mobileMQ.matches) openDaySheet(d);
    });
    grid.append(cell);
  }

  $("#caption").textContent = shortDay(focusDate);
  renderDayList($("#list"), focusDate);
}

async function load() {
  const seq = ++version;
  const month = mode === "Month",
    week = mode === "Week";
  const first = month
    ? new Date(focusDate.getFullYear(), focusDate.getMonth(), 1)
    : focusDate;
  const start =
    mode === "Agenda" ? first : day(first, -((first.getDay() + 6) % 7));
  const count = month ? 42 : week ? 7 : 30;
  const { events: rows } = await api(
    "events?" +
      new URLSearchParams({
        from: day(start, -1).toISOString(),
        to: day(start, count + 1).toISOString(),
      }),
  );
  if (seq !== version) return;
  events = rows.filter((e) => belongs(e, start, count));
  $("#period").textContent = month
    ? first.toLocaleDateString(undefined, { month: "long", year: "numeric" })
    : shortDay(start) + " – " + shortDay(day(start, count - 1));
  for (const b of document.querySelectorAll("#modes button"))
    b.setAttribute("aria-pressed", String(b.dataset.mode === mode));
  draw(start, count);
}

for (const b of document.querySelectorAll("#modes button"))
  b.onclick = run(() => {
    mode = b.dataset.mode;
    return load();
  });

function shift(n) {
  focusDate =
    mode === "Month"
      ? new Date(focusDate.getFullYear(), focusDate.getMonth() + n, 1)
      : day(focusDate, n * (mode === "Week" ? 7 : 30));
  return load();
}
$("#prev").onclick = run(() => shift(-1));
$("#next").onclick = run(() => shift(1));
$("#today").onclick = run(() => {
  focusDate = day(new Date());
  return load();
});

// Touch swipe left/right to navigate months or weeks cleanly on mobile.
let touchStartX = 0,
  touchStartY = 0;
$("#calMain").addEventListener(
  "touchstart",
  (e) => {
    if (e.touches.length !== 1) return;
    touchStartX = e.touches[0].clientX;
    touchStartY = e.touches[0].clientY;
  },
  { passive: true },
);
$("#calMain").addEventListener(
  "touchend",
  (e) => {
    if (mode === "Agenda" || e.changedTouches.length !== 1) return;
    const dx = e.changedTouches[0].clientX - touchStartX;
    const dy = e.changedTouches[0].clientY - touchStartY;
    if (Math.abs(dx) > 64 && Math.abs(dx) > Math.abs(dy) * 1.6) {
      run(() => shift(dx < 0 ? 1 : -1))();
    }
  },
  { passive: true },
);

for (const container of [$("#list"), $("#sheetList"), $("#agendaPane")]) {
  container.onclick = (event) => {
    const id = event.target.closest("[data-event]")?.dataset.event;
    const e = events.find((x) => x.id === id);
    if (!e) return;
    if ($("#daySheet").open) $("#daySheet").close();
    showDetail(e);
  };
}

function showDetail(e) {
  current = e;
  const c = calendarOf(e);
  const last = day(endOfEvent(e), -1);
  const when = e.all_day
    ? [date(eventDay(e)), +last !== +eventDay(e) ? date(last) : null]
        .filter(Boolean)
        .join(" – ") + " · All day"
    : stamp(e.start_iso) + " – " + stamp(e.end_iso);
  $("#info").innerHTML =
    `<h1>${esc(e.title)}</h1><strong class="row">${dot(c)}<span>${esc(c?.name)}</span></strong><p class="accent">${esc(when)}</p>${e.location ? `<p>${esc(e.location)}</p>` : ""}${e.description ? `<pre>${esc(e.description)}</pre>` : ""}`;
  $("#detail").showModal();
}

$("#remove").onclick = run(async () => {
  if (!confirm("Delete this event?")) return;
  await api("events/" + encodeURIComponent(current.id), "DELETE");
  $("#detail").close();
  await load();
});

function setDates(allDay, start, end) {
  f.all_day.checked = allDay;
  for (const [field, value] of [
    [f.start_iso, start],
    [f.end_iso, end],
  ]) {
    field.type = allDay ? "date" : "datetime-local";
    field.step = "1";
    field.value = allDay ? value.slice(0, 10) : value;
  }
  $("#ends").textContent = allDay ? "Ends (exclusive)" : "Ends";
}
f.all_day.onchange = () => {
  const a = f.start_iso.value.slice(0, 10),
    b = f.end_iso.value.slice(0, 10);
  if (f.all_day.checked) {
    setDates(true, a, a && a === b ? local(day(new Date(a + "T00:00"), 1)) : b);
  } else {
    setDates(false, a ? a + "T09:00" : "", b ? b + "T10:00" : "");
  }
};

function editEvent(e) {
  current = e;
  form.reset();
  $("#editor-title").textContent = e ? "Edit event" : "Create event";
  $("#submit-event").textContent = e ? "Save changes" : "Create event";
  f.calendar_id.value =
    e?.calendar_id ||
    (!hidden.has("default")
      ? "default"
      : calendars.find((c) => !hidden.has(c.id))?.id || "default");
  if (e) {
    for (const field of ["title", "location", "description"])
      f[field].value = e[field];
    const value = (iso) => (e.all_day ? dateOnly(iso) : local(new Date(iso)));
    setDates(e.all_day, value(e.start_iso), value(e.end_iso));
  } else {
    const d = local(focusDate).slice(0, 10);
    setDates(false, d + "T09:00", d + "T10:00");
  }
  $("#editor").showModal();
}

$("#add").onclick = () => editEvent(null);
$("#addDesktop").onclick = () => editEvent(null);
$("#addOnDay").onclick = () => editEvent(null);
$("#sheetAdd").onclick = () => {
  if ($("#daySheet").open) $("#daySheet").close();
  editEvent(null);
};
$("#edit").onclick = () => {
  $("#detail").close();
  editEvent(current);
};

form.onsubmit = run(async () => {
  const data = fields(form);
  const start = new Date(data.start_iso),
    end = new Date(data.end_iso);
  if (end <= start) throw Error("Choose an end after the start.");
  const saved = await api(
    current ? "events/" + encodeURIComponent(current.id) : "events",
    current ? "PATCH" : "POST",
    {
      ...data,
      all_day: f.all_day.checked,
      start_iso: start.toISOString(),
      end_iso: end.toISOString(),
    },
  );
  $("#editor").close();
  focusDate = eventDay(saved);
  hidden.delete(saved.calendar_id);
  filters();
  await load();
});

function options(select) {
  const selected = select.value;
  select.replaceChildren(...calendars.map((c) => new Option(c.name, c.id)));
  select.value = calendars.some((c) => c.id === selected)
    ? selected
    : "default";
}

const calendarForm = $("#calendar-editor form"),
  upload = $("#import");
let editing;
function editCalendar(c) {
  editing = c;
  $("#calendar-title").textContent = c ? "Edit calendar" : "Create calendar";
  calendarForm.reset();
  if (c) {
    calendarForm.elements.namedItem("name").value = c.name;
    calendarForm.elements.color.value = c.color;
  }
  $("#calendar-editor").showModal();
}
$("#create").onclick = () => editCalendar(null);
calendarForm.onsubmit = run(async () => {
  await api(
    editing ? "calendars/" + encodeURIComponent(editing.id) : "calendars",
    editing ? "PATCH" : "POST",
    fields(calendarForm),
  );
  $("#calendar-editor").close();
  await renderSettings();
});
$("#calendars").onclick = run(async (event) => {
  const b = event.target.closest("button");
  if (!b) return;
  const c = calendars.find((c) => c.id === b.dataset.id);
  if (b.dataset.action === "edit") return editCalendar(c);
  if (
    !confirm(
      "Delete " +
        c.name +
        " and all its events (" +
        c.event_count +
        ")? This cannot be undone.",
    )
  )
    return;
  await api("calendars/" + encodeURIComponent(c.id), "DELETE");
  await renderSettings();
});
upload.onsubmit = run(async () => {
  const file = upload.elements.file.files[0],
    report = $("#report");
  report.textContent = "";
  if (file.size > 4 * 1024 * 1024)
    throw Error("Choose an .ics file up to 4 MiB.");
  const query = new URLSearchParams({
    calendar_id: upload.elements.calendar_id.value,
  });
  const response = await fetch(
    new URL("../import.ics?" + query, location.href),
    {
      method: "POST",
      headers: { "Content-Type": "text/calendar" },
      body: file,
    },
  );
  if (!response.ok)
    throw Error((await response.text()).slice(0, 200) || "Import failed");
  const { imported, skipped } = await response.json();
  report.textContent = imported + " imported · " + skipped + " skipped";
  upload.elements.file.value = "";
  await renderSettings();
});

async function renderSettings() {
  calendars = (await api("calendars")).calendars;
  options(upload.elements.calendar_id);
  $("#calendars").innerHTML = calendars
    .map(
      (c) => `<div class="row calendar-row">
 <strong>${dot(c)}${esc(c.name)}</strong><small>${c.event_count} ${c.event_count === 1 ? "event" : "events"}</small>
 <button type="button" data-action="edit" data-id="${esc(c.id)}">Edit</button>
 ${c.id === "default" ? "" : `<button type="button" class="danger" data-id="${esc(c.id)}">Delete</button>`}</div>`,
    )
    .join("");
  const widget = await api("widget");
  const stats = [
    { label: "Calendars", value: calendars.length },
    {
      label: "Total events",
      value: calendars.reduce((sum, c) => sum + c.event_count, 0),
    },
    ...widget.metrics,
  ];
  $("#stats").innerHTML = stats
    .map(
      (m) =>
        `<div><h1 class="accent">${esc(m.value)}</h1>${esc(m.label)}</div>`,
    )
    .join("");
}

run(async () => {
  const sp = new URLSearchParams(location.search);
  const id = sp.get("item") || sp.get("event");
  const jumpDate = sp.get("date");
  const openCreate = sp.get("create") === "1";

  if (settings && !id) {
    $("#settings").hidden = false;
    $("#switch").href = "./";
    $("#switch").textContent = "Back to calendar";
    $("#feed").value = $("#download").href;
    $("#copy").onclick = run(async () => {
      try {
        await navigator.clipboard.writeText($("#feed").value);
        notice("URL copied");
      } catch {
        $("#feed").select();
        notice("Copy the selected URL with your keyboard.");
      }
    });
    return renderSettings();
  }

  calendars = (await api("calendars")).calendars;
  options(f.calendar_id);
  filters();

  if (jumpDate && /^\d{4}-\d{2}-\d{2}$/.test(jumpDate)) {
    const parsed = new Date(jumpDate + "T00:00");
    if (!Number.isNaN(parsed.getTime())) focusDate = parsed;
  }

  let linked;
  if (id) {
    try {
      linked = await api("events/" + encodeURIComponent(id));
      focusDate = eventDay(linked);
    } catch (e) {
      notice(e.message, true);
    }
  }

  $("#schedule").hidden = false;
  await load();
  if (linked) showDetail(linked);
  else if (openCreate) editEvent(null);
  else if (jumpDate && mobileMQ.matches) openDaySheet(focusDate);
})();
