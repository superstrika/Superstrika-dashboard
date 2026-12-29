// Battery, kicker capacitor and current on the Info page, with a live graph of the last minutes.
import { h, get, state } from "./app.js";

const SPAN = 120000; // ms shown in the graphs
const W = 300, H = 84, PAD = 4;
const NAMES = { ok: "Good", warning: "Getting low", low: "Empty, change it now", none: "Not connected" };
const NS = "http://www.w3.org/2000/svg";
const svg = (tag, attributes) => {
  const el = document.createElementNS(NS, tag);
  for (const [k, v] of Object.entries(attributes)) el.setAttribute(k, v);
  return el;
};

// One measurement: value, line and tooltip. limits are drawn when the values come near them.
function graph(title, unit, digits, minSpan) {
  const value = h("b"), note = h("span.small.dim"), range = h("span.small.dim"), tip = h("div.tip", { hidden: true });
  const plot = svg("svg", { viewBox: `0 0 ${W} ${H}`, preserveAspectRatio: "none", role: "img" });
  const line = svg("path", { class: "line" }), cross = svg("line", { class: "cross", y1: 0, y2: H, visibility: "hidden" }), marks = svg("g", {});
  plot.append(marks, line, cross);
  const labels = h("div.limits"), box = h("div.plot", plot, labels, tip);
  const el = h("div.meter", h("div.small.dim", title), h("div.now", value, note), box, h("div.row.between.small.dim", h("span", "2 min ago"), range, h("span", "now")));
  let points = [], limits = [], pointer = null;
  const text = (v) => v.toFixed(digits) + " " + unit;
  const x = (t, end) => W * (1 - (end - t) / SPAN);

  function draw() {
    const end = Date.now();
    points = points.filter((p) => end - p.t < SPAN);
    if (!points.length) { line.setAttribute("d", ""); marks.replaceChildren(); labels.replaceChildren(); range.textContent = ""; return; }
    const values = points.map((p) => p.v), min = Math.min(...values), max = Math.max(...values);
    let low = min, high = max;
    for (const l of limits) if (l.v > min - minSpan && l.v < max + minSpan) { low = Math.min(low, l.v); high = Math.max(high, l.v); }
    const extra = Math.max(0, minSpan - (high - low)) / 2 + (high - low) * 0.08;
    low -= extra; high += extra;
    const y = (v) => PAD + (H - 2 * PAD) * (1 - (v - low) / (high - low));
    let d = "", last = 0;
    for (const p of points) { d += (p.t - last > 12000 ? "M" : "L") + x(p.t, end).toFixed(1) + " " + y(p.v).toFixed(1); last = p.t; }
    line.setAttribute("d", d);
    const seen = limits.filter((l) => l.v > low && l.v < high);
    marks.replaceChildren(...seen.map((l) => svg("line", { class: "limit", x1: 0, x2: W, y1: y(l.v), y2: y(l.v) })));
    labels.replaceChildren(...seen.map((l) => h("span", { style: `top:${(100 * y(l.v)) / H}%` }, `${l.name} ${l.v}`)));
    range.textContent = `${min.toFixed(digits)} to ${text(max)}`;
    plot.setAttribute("aria-label", `${title}, last 2 minutes: ${range.textContent}`);
    if (pointer !== null) {
      const at = end - SPAN * (1 - pointer), near = points.reduce((a, b) => (Math.abs(b.t - at) < Math.abs(a.t - at) ? b : a));
      const px = x(near.t, end);
      cross.setAttribute("x1", px); cross.setAttribute("x2", px); cross.setAttribute("visibility", "visible");
      tip.hidden = false;
      tip.replaceChildren(h("b", text(near.v)), " " + Math.round((end - near.t) / 1000) + " s ago");
      tip.style.left = Math.min(78, Math.max(22, (100 * px) / W)) + "%";
    } else { cross.setAttribute("visibility", "hidden"); tip.hidden = true; }
  }
  box.addEventListener("pointermove", (e) => { const r = box.getBoundingClientRect(); pointer = Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)); draw(); });
  box.addEventListener("pointerleave", () => { pointer = null; draw(); });
  return {
    el,
    add(t, v, extra = "", lines = []) {
      el.hidden = v === null;
      if (v === null) return;
      limits = lines;
      value.textContent = text(v);
      note.textContent = extra;
      if (points.at(-1)?.t !== t) points.push({ t, v });
      draw();
    },
  };
}

export function powerPanel(later) {
  const status = h("p.small.dim"), problem = h("p.problem"), level = h("div.level", { role: "meter", "aria-label": "Battery level", "aria-valuemin": 0, "aria-valuemax": 100 }, h("i"));
  const battery = graph("Battery", "V", 2, 0.4), kicker = graph("Kicker capacitor", "V", 1, 2), current = graph("Current", "A", 2, 0.5);
  const head = h("div.battery", h("b"), h("span")), meters = h("div.meters", battery.el, kicker.el, current.el);
  const body = h("div.stack", h("div", head, level), meters);
  const setup = h("p.small", h("span.dim", "Nothing is set up yet. "), h("a", { href: "#settings" }, "Choose the ADC inputs in Settings"));
  const el = h("div.panel.stack", h("div", h("h2", "Power"), status), problem, body, setup);
  let closed = false, timer = 0, offset = null;

  function show(m) {
    body.hidden = !m.used;
    setup.hidden = m.used;
    problem.textContent = m.error;
    status.textContent = !m.used ? "" : m.paused ? "Not measured while a program runs. You can change that in Settings." : m.slow ? "Every 5 seconds while a program runs" : "Live";
    if (!m.used || m.error) return;
    // The Pi's clock may be wrong, so only its steps are used.
    const at = Date.parse(m.time);
    offset ??= Date.now() - at;
    if (Math.abs(Date.now() - at - offset) > 8000 && !m.paused) offset = Date.now() - at;
    const t = at + offset;
    head.parentElement.hidden = m.battery === null;
    if (m.battery !== null) {
      head.className = "battery " + m.state;
      head.children[0].textContent = m.level === null ? "–" : `${m.level} %`;
      head.children[1].textContent = NAMES[m.state];
      level.className = "level " + m.state;
      level.firstChild.style.width = (m.level ?? 0) + "%";
      level.setAttribute("aria-valuenow", m.level ?? 0);
    }
    battery.add(t, m.battery, "", m.state === "none" ? [] : [{ v: m.warn, name: "Warning" }, { v: m.alarm, name: "Alert" }]);
    kicker.add(t, m.kicker);
    current.add(t, m.current, m.battery !== null && m.current !== null && m.state !== "none" ? `${(m.battery * m.current).toFixed(1)} W` : "");
  }
  async function tick() {
    if (closed) return;
    let wait = 500;
    if (!document.hidden) {
      try { const m = await get("measurements"); if (!closed) show(m); if (!m.used) wait = 10000; } catch (e) { problem.textContent = e.message; wait = 3000; }
    }
    if (state.run.running) wait = 5000;
    if (!closed) timer = setTimeout(tick, wait);
  }
  later(() => { closed = true; clearTimeout(timer); });
  tick();
  return el;
}
