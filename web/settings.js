import { h, get, api, post, attempt, toast, state } from "./app.js";

const KINDS = { mpu6050: "MPU6050 gyro", hmc5883l: "HMC5883L compass", vcnl4040: "VCNL4040 proximity sensor", ads1x15: "ADS1x15 analog converter", serial: "Serial devices", "camera-pi": "Pi cameras", "camera-usb": "USB cameras" };
const PINS = { DRIBBLER_PIN: "Dribbler", KICKER_PIN: "Kicker", SERVO_PIN: "Camera servo", RELAY_PIN: "Relay", START_BUTTON_PIN: "Start button", TCRT_PINS: "Line sensors" };

export function open(root) {
  root.classList.add("settings");
  root.append(h("h1", "Settings"), h("p.empty", "Loading…"));
  attempt(async () => {
    const [data, layouts] = await Promise.all([get("config"), fetch("pinouts.json").then((r) => r.json())]);
    draw(root, data, layouts);
  });
  return () => {};
}

function draw(root, data, layouts) {
  const c = data.config, boxes = {}, known = data.constants || {};
  const field = (key, label, props = {}, help) => {
    const input = h("input", { value: c[key] ?? "", ...props });
    boxes[key] = input;
    return h("label.field", h("span", label), input, help ? h("span.small.dim", help) : null, h("span.problem"));
  };
  const check = (key, label) => { const box = h("input", { type: "checkbox", checked: c[key] }); boxes[key] = box; return h("label.check", box, label); };
  const list = (v) => (v === undefined || v === null ? [] : Array.isArray(v) ? v : [v]);
  const numbers = (text) => text.split(/[\s,]+/).filter(Boolean).map((t) => (/^\d+$/.test(t) ? +t : -1));

  const pi = h("select", h("option", { value: "auto", selected: c.piModel === "auto" }, `Detect (${state.session.model || "unknown"})`), Object.entries(layouts).map(([k, m]) => h("option", { value: k, selected: c.piModel === k }, m.name)));

  const motorPins = list(c.pins.MOTOR_PINS), standard = list(known.MOTOR_PINS);
  const motors = c.motorNames.map((name, i) => ({
    name: h("input", { value: name, "aria-label": "Name" }),
    pins: h("input", { value: motorPins.slice(i * 2, i * 2 + 2).join(", "), placeholder: standard.slice(i * 2, i * 2 + 2).join(", "), "aria-label": "GPIO pair for " + name }),
    flip: h("input", { type: "checkbox", checked: c.motorFlip[i] }),
  }));
  const pins = {};
  const pinFields = Object.entries(PINS).map(([key, label]) => {
    pins[key] = h("input", { value: list(c.pins[key]).join(", "), placeholder: list(known[key]).join(", ") || "not set" });
    boxes["pins." + key] = pins[key];
    return h("label.field", h("span", label + (data.pinNames[key] > 1 ? ` (${data.pinNames[key]} GPIOs)` : "")), pins[key], h("span.problem"));
  });
  const labels = h("textarea", { rows: 4, placeholder: "26: Status light", value: Object.entries(c.pinLabels || {}).map(([p, t]) => `${p}: ${t}`).join("\n") });
  const matches = Object.fromEntries(Object.entries(KINDS).map(([k]) => [k, h("textarea", { rows: 2, value: (c.matches?.[k] || []).join("\n") })]));

  // --- power measurement ---
  const w = c.power, power = {};
  const input = (key, value, props = {}) => (boxes["power." + key] = power[key] = h("input", { value, inputMode: "decimal", ...props }));
  const wrap = (label, el, help) => h("label.field", h("span", label), el, help ? h("span.small.dim", help) : null, h("span.problem"));
  const number = (el) => parseFloat(el.value.replace(",", "."));
  const address = (boxes["power.address"] = h("select", [0x48, 0x49, 0x4a, 0x4b].map((a) => h("option", { value: a, selected: a === w.address }, "0x" + a.toString(16).toUpperCase()))));
  const raw = (m) => get(`measurements/input?bus=${number(power.bus)}&address=${address.value}&input=${m.pin.value}`).then((r) => r.volts);
  const meters = [["battery", "Battery voltage", "V", "Volts per volt at the ADC (divider ratio)"], ["kicker", "Kicker capacitor voltage", "V", "Volts per volt at the ADC (divider ratio)"], ["current", "Main current", "A", "Amps per volt at the ADC"]].map(([key, title, unit, factorLabel]) => {
    const m = { key, pin: h("select", h("option", { value: -1 }, "Not connected"), [0, 1, 2, 3].map((i) => h("option", { value: i, selected: w[key].input === i }, `A${i} (input ${i + 1})`))) };
    boxes[`power.${key}.input`] = m.pin;
    m.factor = input(key + ".factor", w[key].factor);
    m.offset = input(key + ".offset", w[key].offset);
    const real = h("input", { inputMode: "decimal", placeholder: "Measured value in " + unit, "aria-label": `${title}: measured value` });
    const calibrate = () => attempt(async () => {
      const want = number(real);
      if (!want) throw new Error("Measure the real value first and enter it");
      const volts = (await raw(m)) - (number(m.offset) || 0);
      if (Math.abs(volts) < 0.02) throw new Error("The ADC sees almost nothing on this input. Check the input and the wiring");
      m.factor.value = +(want / volts).toFixed(4);
      toast("Calibrated. Save the settings to use it");
    });
    const zero = () => attempt(async () => { m.offset.value = +(await raw(m)).toFixed(4); toast("Zero is set. Save the settings to use it"); });
    m.el = h("div.stack.meterset", { style: "gap:10px" }, h("h3", title), h("div.two", wrap("ADC input", m.pin), wrap(factorLabel, m.factor), wrap("ADC volts at zero", m.offset, key === "current" ? "Often 2.5 V for sensors that measure both directions" : "Normally 0")),
      h("div.row", h("div.grow", { style: "max-width:240px" }, real), h("button", { onclick: calibrate }, "Calibrate"), h("button", { onclick: zero }, key === "current" ? "No current now: set zero" : "0 V now: set zero")));
    return m;
  });
  const duringRun = h("input", { type: "checkbox", checked: w.duringRun });

  const problem = h("p.problem", { role: "alert" });
  const card = (title, text, ...children) => h("section.panel.stack", h("div", h("h2", title), text ? h("p.small.dim", text) : null), ...children);

  async function save() {
    problem.textContent = "";
    for (const [, el] of Object.entries(boxes)) { el.classList.remove("invalid"); const p = el.parentElement.querySelector(".problem"); if (p) p.textContent = ""; }
    const next = { ...c, piModel: pi.value, pins: {}, pinLabels: {}, matches: { ...c.matches } };
    for (const key of ["projectDir", "moduleDir", "mainFile", "python", "modelsDir", "logPath"]) next[key] = boxes[key].value.trim();
    for (const key of ["port", "previewFps", "previewQuality"]) next[key] = +boxes[key].value;
    for (const key of ["lowVoltageAlert", "rebootAlert", "stopPinsOnExit"]) next[key] = boxes[key].checked;
    next.power = { bus: number(power.bus), address: +address.value, cells: number(power.cells), warn: number(power.warn), alarm: number(power.alarm), duringRun: duringRun.checked };
    for (const m of meters) next.power[m.key] = { input: +m.pin.value, factor: number(m.factor), offset: number(m.offset) };
    // NaN would arrive as null and quietly keep the old value.
    const wrong = Object.entries(power).filter(([, el]) => !Number.isFinite(number(el)));
    if (wrong.length) {
      for (const [, el] of wrong) { el.classList.add("invalid"); el.parentElement.querySelector(".problem").textContent = "Enter a number"; }
      problem.textContent = "Some settings cannot be used.";
      wrong[0][1].scrollIntoView({ block: "center" });
      return;
    }
    next.motorNames = motors.map((m, i) => m.name.value.trim() || "Motor " + (i + 1));
    next.motorFlip = motors.map((m) => m.flip.checked);
    if (motors.some((m) => m.pins.value.trim())) {
      // Empty rows keep the pins from the robot code.
      const all = motors.flatMap((m, i) => (m.pins.value.trim() ? numbers(m.pins.value) : standard.slice(i * 2, i * 2 + 2)));
      if (motors.some((m) => m.pins.value.trim() && numbers(m.pins.value).length !== 2)) { problem.textContent = "Each motor needs two GPIO numbers."; return; }
      next.pins.MOTOR_PINS = all;
    }
    for (const [key, el] of Object.entries(pins)) if (el.value.trim()) next.pins[key] = numbers(el.value);
    for (const line of labels.value.split("\n").filter((l) => l.trim())) {
      const m = line.match(/^\s*(\d+)\s*[:=]\s*(.+)$/);
      if (!m || +m[1] > 27) { problem.textContent = `"${line}" is not a pin label. Write it like 26: Status light.`; return; }
      next.pinLabels[m[1]] = m[2].trim();
    }
    for (const [k, el] of Object.entries(matches)) next.matches[k] = el.value.split("\n").map((l) => l.trim()).filter(Boolean);
    try {
      const r = await api("PUT", "config", next);
      Object.assign(c, next);
      toast(r.restart ? "Saved. The new port works after the dashboard restarts." : "Saved");
    } catch (e) {
      const rest = [];
      for (const [key, text] of Object.entries(e.fields || {})) {
        const el = boxes[key];
        if (!el) { rest.push(text); continue; }
        el.classList.add("invalid");
        el.parentElement.querySelector(".problem").textContent = text;
      }
      problem.textContent = [e.message, ...rest].join(". ");
      root.querySelector(".invalid")?.scrollIntoView({ block: "center" });
    }
  }

  const old = h("input", { type: "password", autocomplete: "current-password" }), fresh = h("input", { type: "password", autocomplete: "new-password", minLength: 8 });
  root.replaceChildren(h("h1", "Settings"), ...[
    data.warning ? h("div.notice.bad", data.warning) : null,
    card("Robot code", "The dashboard only reads these files.", h("div.two", field("projectDir", "Project folder"), field("moduleDir", "Module folder", {}, "Inside the project folder"), field("mainFile", "Main file"), field("python", "Python"),
      field("modelsDir", "Models folder"), field("logPath", "Log file", { placeholder: known.LOG_PATH || "" }, "Empty: LOG_PATH from the robot code"))),
    card("Raspberry Pi", "", h("label.field", h("span", "Model, for the pin layout"), pi)),
    card("Motors", "Empty GPIO fields use consts/data.py. Changes here affect this dashboard only, not the robot code.",
      ...motors.map((m) => h("div.two", { style: "align-items:end" }, h("label.field", h("span", "Name"), m.name), h("label.field", h("span", "GPIO pair"), m.pins), h("label.check", m.flip, "Reverse direction")))),
    card("Other pins", "", h("div.two", pinFields), h("label.field", h("span", "Names for other GPIOs, one per line"), labels)),
    card("Power measurement", "What is connected to the ADS1x15 analog converter. To calibrate, measure the real value with a multimeter, enter it and press Calibrate.",
      h("div.two", wrap("ADC address", address), wrap("I2C bus", input("bus", w.bus))), ...meters.map((m) => m.el)),
    card("Battery", "The alerts need the battery input above.", h("div.two", wrap("Warning below (V)", input("warn", w.warn)), wrap("Alert below (V)", input("alarm", w.alarm)), wrap("LiPo cells in series", input("cells", w.cells), "3 for an 11.1 V battery. Used for the level in percent")),
      h("label.check", duringRun, "Keep measuring while a program runs, every 5 seconds"), h("p.small.dim", "Turn this off if the robot code reads the same ADC and gets wrong values.")),
    card("Programs for each device", "These are offered next to the device on the Info page. One path per line.", h("div.two", Object.entries(matches).map(([k, el]) => h("label.field", h("span", KINDS[k]), el)))),
    card("Live preview", "Lower values leave more of the processor for the robot.", h("div.two", field("previewFps", "Pictures per second", { type: "number", min: 0.5, max: 30, step: 0.5 }), field("previewQuality", "Picture quality (10 to 95)", { type: "number", min: 10, max: 95 }))),
    card("Alerts and safety", "", check("lowVoltageAlert", "Warn about low voltage"), check("rebootAlert", "Explain unexpected reboots"), check("stopPinsOnExit", "Switch off motor, dribbler and kicker pins when a program ends")),
    card("Dashboard", "", h("div.two", field("port", "Port", { type: "number", min: 1, max: 65535 }, "Needs a restart of the dashboard"))),
    h("div.save", problem, h("div.row", h("button.primary", { onclick: save }, "Save settings"))),
    card("Password", "A new password logs out every other browser.", h("div.two", h("label.field", h("span", "Current password"), old), h("label.field", h("span", "New password, at least 8 characters"), fresh)),
      h("div", h("button", { onclick: () => attempt(async () => { await post("password", { old: old.value, new: fresh.value }); old.value = fresh.value = ""; toast("Password changed"); }) }, "Change password"))),
  ].filter(Boolean));
  for (const [key, text] of Object.entries(data.fields || {})) if (boxes[key]) { boxes[key].classList.add("invalid"); boxes[key].parentElement.querySelector(".problem").textContent = text; }
}
