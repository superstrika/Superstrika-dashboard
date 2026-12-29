// The camera panel: live view and camera controls, for the Info and the Capture page. On the Info
// page it also has the live model test. The Capture page passes extra options for the camera.
import { h, post, attempt, toast, on } from "./app.js";

export function cameraPanel(later, capture = null) {
  const kept = new Map(); // camera -> its settings, so that switching cameras keeps them
  const el = h("div.panel", { hidden: true });
  let devices = [], data = null, device = null, crop = null, area = null, values = {}, focus = null, live = false, opening = false, mode = "live", testSettings = {};
  const picture = h("div.picture"), box = h("div.box", { hidden: true }), info = h("p.small.dim"), side = h("div.stack");

  function setDevices(list, d) { devices = list; data = d; }

  async function begin(m, extra = {}) {
    if (opening) return;
    opening = true;
    mode = m;
    live = false;
    side.replaceChildren();
    info.textContent = "";
    picture.replaceChildren(m === "test" ? "Loading the model. This can take a minute on the Pi…" : "Starting the camera…");
    picture.classList.toggle("crop", m === "live");
    await attempt(() => post("camera/start", { mode: m, kind: device.kind.replace("camera-", ""), index: device.index, crop, lensPosition: focus, ...capture?.(), ...extra }))
      ?? picture.replaceChildren("The camera is off");
    opening = false;
  }
  function show(d) {
    if (capture && device) kept.set(device.where, { crop, focus, values });
    device = d;
    ({ crop, focus } = kept.get(d.where) || { crop: null, focus: null });
    area = null;
    el.hidden = false;
    draw();
    begin("live");
    if (!capture) el.scrollIntoView({ behavior: "smooth", block: "start" });
  }
  function close() {
    if (el.hidden) return;
    el.hidden = true;
    picture.replaceChildren();
    post("camera/stop").catch(() => {});
  }
  function draw() {
    el.replaceChildren(h("div.row.between", h("div", h("h2", device.name), h("p.small.dim", device.where)), capture ? null : h("div.row",
      h("button", { onclick: () => begin("live") }, "Live view"), h("button", { onclick: testForm }, "Model test"), h("button", { onclick: close }, "Close"))),
      h("div.camera", h("div.stack", { style: "gap:8px" }, picture, info), side));
  }

  // --- model test ---
  function testForm() {
    const pi = device.kind === "camera-pi";
    const saved = { top: pi, focal: 199.45, servo: data.constants?.MID_ANGLE ?? 35, ...testSettings };
    const model = h("select", (data.models || []).map((m) => h("option", { selected: m === (saved.model || data.models.at(-1)) }, m)));
    const top = h("input", { type: "checkbox", checked: saved.top }), focal = h("input", { type: "number", step: "any", min: 1, value: saved.focal }), servo = h("input", { type: "number", min: 0, max: 180, value: saved.servo });
    const distance = h("div.two", h("label.field", h("span", "Focal length (pixels)"), focal), h("label.field", h("span", "Camera servo angle (°)"), servo));
    const update = () => { distance.hidden = top.checked; };
    top.addEventListener("change", update);
    update();
    servo.addEventListener("change", () => { if (mode === "test" && live) attempt(() => post("camera/command", { cmd: "servoAngle", value: +servo.value })); });
    results.replaceChildren();
    side.replaceChildren(h("h3", "Model test"), h("p.small.dim", "Uses the robot's own camera code, so it finds what the robot would find."),
      h("label.field", h("span", "Model"), model), h("label.check", top, "Top camera with mirror (angle only)"), distance,
      h("div", h("button.primary", { disabled: !data.models?.length, onclick: async () => {
        testSettings = { model: model.value, top: top.checked, focal: +focal.value, servo: +servo.value };
        const keep = [...side.children];
        await begin("test", { model: model.value, topCamera: top.checked, focalLength: +focal.value, servoAngle: +servo.value });
        side.replaceChildren(...keep);
      } }, "Start test")), results);
  }
  const results = h("div.values");

  // --- live view ---
  function controls(list) {
    const before = kept.get(device.where)?.values || {};
    const changed = list.filter((c) => c.name in before && c.name !== "LensPosition" && before[c.name] !== c.value);
    for (const c of changed) c.value = before[c.name];
    values = Object.fromEntries(list.map((c) => [c.name, c.value]));
    if (values.LensPosition !== undefined) focus = values.LensPosition;
    const update = [];
    const refresh = () => update.forEach((f) => f());
    const send = queue((name) => ({ cmd: "set", name, value: values[name] }));
    const items = list.map((c) => {
      if (c.kind === "switch") {
        const box = h("input", { type: "checkbox", checked: c.value, onchange: () => { values[c.name] = box.checked; refresh(); send(c.name); } });
        return h("label.check", box, c.label);
      }
      const range = h("input", { type: "range", min: c.min, max: c.max, step: c.step, value: c.value, "aria-label": c.label });
      const number = h("input", { type: "number", min: c.min, max: c.max, step: c.step, value: c.value, "aria-label": c.label });
      const set = (v) => { if (!Number.isFinite(v)) return; values[c.name] = v; range.value = v; if (document.activeElement !== number) number.value = v; if (c.name === "LensPosition") focus = v; send(c.name); };
      range.addEventListener("input", () => set(+range.value));
      number.addEventListener("change", () => set(Math.min(c.max, Math.max(c.min, +number.value))));
      const row = h("div.slider", h("span", c.label), range, number);
      if (c.needsOff) update.push(() => { const off = values[c.needsOff]; range.disabled = number.disabled = off; row.classList.toggle("off", off); });
      return row;
    });
    refresh();
    changed.forEach((c) => send(c.name));
    side.replaceChildren(h("h3", "Picture"), ...items, items.length ? "" : h("p.small.dim", "This camera has no controls that can be changed."),
      h("div.row", h("button", { onclick: () => setCrop(null) }, "Whole picture"), device.kind === "camera-pi" ? h("button", { onclick: copy }, "Copy as flags") : null),
      h("p.small.dim", "Drag on the picture to crop it to a square." + (device.kind === "camera-usb" ? (capture ? "" : " For USB cameras the crop only changes this view.") : "")));
  }
  // queue sends one command at a time and skips values that are already old.
  function queue(make) {
    const waiting = new Set();
    let busy = false;
    return async (name) => {
      waiting.add(name);
      if (busy) return;
      busy = true;
      while (waiting.size) {
        const next = waiting.values().next().value;
        waiting.delete(next);
        // A command that was on its way while the camera was switched has no one to answer it.
        await post("camera/command", make(next)).catch((e) => { if (live) toast(e.message, true); });
      }
      busy = false;
    };
  }
  async function setCrop(c) {
    const r = await attempt(() => post("camera/command", { cmd: "crop", crop: c }));
    if (r) crop = r.crop;
  }
  async function copy() {
    const text = `--lensPosition ${(focus ?? 0).toFixed(1)} --scalerCrop ${crop[0]} ${crop[1]} ${crop[2]} ${crop[2]}`;
    // The clipboard needs HTTPS, which the Pi does not have.
    const field = h("textarea", { value: text, style: "position:fixed;opacity:0" });
    document.body.append(field);
    field.select();
    const done = document.execCommand("copy");
    field.remove();
    toast(done ? "Copied: " + text : text);
  }
  let from = null;
  const at = (e) => { const r = picture.getBoundingClientRect(); return [Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)), Math.min(1, Math.max(0, (e.clientY - r.top) / r.height))]; };
  const square = (a, b) => {
    const s = Math.min(Math.max(Math.abs(b[0] - a[0]), Math.abs(b[1] - a[1])), b[0] < a[0] ? a[0] : 1 - a[0], b[1] < a[1] ? a[1] : 1 - a[1]);
    return [b[0] < a[0] ? a[0] - s : a[0], b[1] < a[1] ? a[1] - s : a[1], s];
  };
  picture.addEventListener("pointerdown", (e) => { if (!live || mode !== "live") return; from = at(e); picture.setPointerCapture(e.pointerId); });
  picture.addEventListener("pointermove", (e) => {
    if (!from) return;
    const [x, y, s] = square(from, at(e));
    box.hidden = false;
    Object.assign(box.style, { left: x * 100 + "%", top: y * 100 + "%", width: s * 100 + "%", height: s * 100 + "%" });
  });
  const end = (e) => {
    if (!from) return;
    const [x, y, s] = square(from, at(e));
    from = null;
    box.hidden = true;
    if (e.type === "pointerup" && s > 0.05) setCrop([crop[0] + x * crop[2], crop[1] + y * crop[2], s * crop[2]].map(Math.round));
  };
  picture.addEventListener("pointerup", end);
  picture.addEventListener("pointercancel", end);

  later(on("camera", (m) => {
    if (el.hidden) return;
    if (m.event === "opened") { if (mode === "live" && m.mode === "live") { crop = m.crop; area = m.area; controls(m.controls); } } else if (m.event === "info") {
      info.textContent = `Sharpness ${m.sharpness} · ${m.fps} pictures/s` + (m.lensPosition != null ? ` · lens at ${m.lensPosition.toFixed(1)}` : "");
    } else if (m.event === "objects") {
      info.textContent = `${m.fps} detections per second`;
      const names = { Ball: "Ball", BlueGoal: "Blue goal", YellowGoal: "Yellow goal" };
      results.replaceChildren(...Object.entries(m.objects).map(([k, v]) => h("div", h("b", !v ? "Not found" : (v.distance !== null ? v.distance + " cm, " : "") + v.angle + "°"), h("span", names[k] || k))));
    } else if (m.event === "failed") { live = false; picture.replaceChildren("The camera is off"); toast(m.error, true); } else if (m.event === "closed") {
      live = false;
      if (!opening) picture.replaceChildren("The camera is off");
    }
  }));
  later(on("camerawindows", (names) => {
    if (el.hidden) return;
    live = true;
    picture.replaceChildren(h("img", { src: `api/stream?from=camera&window=${encodeURIComponent(names[0])}&t=${Date.now()}`, alt: "Live camera picture", draggable: false }), box);
  }));
  later(close);
  return { el, picture, setDevices, show, close, restart: () => { kept.set(device.where, { crop, focus, values }); begin("live"); }, ready: () => live && !el.hidden };
}
