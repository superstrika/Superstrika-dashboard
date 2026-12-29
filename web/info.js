import { h, get, post, attempt, toast, confirm, on, state } from "./app.js";
import { cameraPanel } from "./camera.js";
import { powerPanel } from "./power.js";

const READABLE = ["mpu6050", "hmc5883l", "vcnl4040", "ads1x15"];
const time = (s) => { const d = Math.floor(s / 86400), hr = Math.floor(s / 3600) % 24, m = Math.floor(s / 60) % 60; return d ? `${d} d ${hr} h` : hr ? `${hr} h ${m} min` : `${m} min`; };

export function open(root) {
  let closed = false, timer = 0, data = null, layout = null, pins = {}, selected = null, active = false, spinning = false;
  const cleanups = [];
  const later = (fn) => cleanups.push(fn);

  // --- commands. "active" means that the helper on the Pi holds pins for us. ---
  async function hw(message) {
    const answer = await post("hw", message);
    active = true;
    return answer;
  }
  // While something turns, the Pi must hear from us, or it stops everything after a second.
  let pinging = false, lastPing = 0;
  const pinger = setInterval(async () => {
    if (!active || pinging || state.run.running || Date.now() - lastPing < (spinning ? 250 : 5000)) return;
    pinging = true;
    lastPing = Date.now();
    await post("hw", { cmd: "ping" }).catch(() => {});
    pinging = false;
  }, 100);
  later(() => clearInterval(pinger));
  const leave = () => { if (active) navigator.sendBeacon("api/hw/release", new Blob(["{}"], { type: "application/json" })); };
  addEventListener("pagehide", leave);
  later(() => { removeEventListener("pagehide", leave); leave(); });

  // --- stats ---
  const stats = h("div.stats");
  const tile = (value, label, hot) => h("div" + (hot ? ".hot" : ""), h("b", value), h("span", label));
  async function refresh() {
    if (closed || document.hidden || state.run.running) return;
    try {
      const s = await get("stats");
      stats.replaceChildren(tile(s.temp.toFixed(0) + " °C", s.temp >= 80 ? "Too hot, slowing down" : "Temperature", s.temp >= 80), tile(s.cpu.toFixed(0) + " %", "Processor"),
        tile((s.memUsed / 1024).toFixed(1) + " GB", `Memory of ${(s.memTotal / 1024).toFixed(1)} GB`), tile(s.diskFree.toFixed(0) + " GB", "Free storage"),
        tile(time(s.uptime), "Running for"), tile(s.lowNow ? "Low" : "OK", "Pi 5 V supply", s.lowNow));
    } catch { /* the next try may work */ }
  }
  timer = setInterval(refresh, 3000);
  later(() => clearInterval(timer));

  const power = async (action, title, text, button) => {
    if (await confirm(title, text, button, true)) await attempt(async () => { await post("power", { action }); toast(action === "reboot" ? "The Pi is rebooting. This page returns by itself." : "The Pi is turning off"); });
  };
  const paused = h("div.notice", { hidden: true }, "A program is running, so the hardware tools are paused. ", h("a", { href: "#runner" }, "Go to the program"));
  const pinBox = h("div.panel"), motorBox = h("div.panel"), deviceBox = h("div.panel"), camera = cameraPanel(later);
  const tools = h("div.stack", h("div.columns", pinBox, h("div.stack", motorBox, deviceBox)), camera.el);
  root.append(h("div.row.between", h("div", h("h1", state.session.hostname), h("p.dim.small", state.session.model)), h("div.row",
    h("button", { onclick: () => power("reboot", "Reboot the Pi?", "Running programs stop. The dashboard is back in about a minute.", "Reboot") }, "Reboot"),
    h("button.danger", { onclick: () => power("poweroff", "Turn off the Pi?", "To start it again, you need to disconnect and reconnect its power.", "Turn off") }, "Turn off"))),
    stats, powerPanel(later), paused, tools);

  // --- pins ---
  const constant = (name) => {
    const own = data.config.pins?.[name];
    const v = own?.length ? own : data.constants?.[name];
    return v === undefined || v === null ? [] : Array.isArray(v) ? v : [v];
  };
  function uses() {
    const map = {};
    constant("MOTOR_PINS").forEach((p, i) => { map[p] = `Motor: ${data.config.motorNames[i >> 1]}`; });
    constant("DRIBBLER_PIN").forEach((p) => { map[p] = "Dribbler"; });
    for (const [name, label] of [["KICKER_PIN", "Kicker"], ["SERVO_PIN", "Camera servo"], ["RELAY_PIN", "Relay"], ["START_BUTTON_PIN", "Start button"], ["TCRT_PINS", "Line sensor"]]) constant(name).forEach((p) => { map[p] = label; });
    for (const [p, label] of Object.entries(data.config.pinLabels || {})) if (label) map[p] = label;
    return map;
  }
  const held = {}; // GPIO -> what we did with it
  async function readPins() {
    if (state.run.running) return;
    const list = await attempt(() => get("pins"));
    if (!list) return;
    pins = Object.fromEntries(list.map((p) => [p.gpio, p]));
    drawPins();
  }
  function drawPins() {
    if (!data || !layout) return;
    const map = uses();
    const cell = (p) => {
      if (p.gpio === undefined) return h("button.pin." + (p.power === "GND" ? "gnd" : p.power.startsWith("5") ? "v5" : "v3"), { disabled: true, title: p.power }, String(p.pin));
      const now = pins[p.gpio], high = held[p.gpio]?.value > 0 || (!held[p.gpio] && now?.level === "hi");
      return h("button.pin" + (map[p.gpio] ? ".used" : p.bus ? "." + p.bus : "") + (high ? ".high" : ""), {
        "aria-pressed": String(selected === p), "aria-label": `Pin ${p.pin}, GPIO ${p.gpio}, ${map[p.gpio] || p.func || "free"}${high ? ", high" : ""}`,
        onclick: () => { selected = p; drawPins(); },
      }, String(p.pin));
    };
    const name = (p, side) => h("div.name" + side, p.gpio === undefined ? p.power : [h("b", "GPIO " + p.gpio), " " + (map[p.gpio] || p.func)]);
    const rows = [];
    for (let i = 0; i < layout.pins.length; i += 2) rows.push(name(layout.pins[i], ".left"), cell(layout.pins[i]), cell(layout.pins[i + 1]), name(layout.pins[i + 1], ""));
    const key = (color, text) => h("span", h("i", { style: "background:" + color }), text);
    pinBox.replaceChildren(h("div.row.between", h("div", h("h2", "Pins"), h("p.small.dim", layout.name)), h("button", { onclick: readPins }, "Read again")),
      h("div.header", rows), h("div.legend", key("#7b4315", "Robot part"), key("#29577c", "I2C"), key("#5d4387", "UART"), key("#236259", "SPI"), key("#a83a3a", "5 V"), key("#a3672a", "3.3 V"), h("span", h("i", { style: "border:2px solid var(--good)" }), "High")),
      pinDetail(map));
  }
  function pinDetail(map) {
    const p = selected;
    if (!p) return h("div.pinbox.dim.small", "Click a GPIO to read or control it.");
    const now = pins[p.gpio], mine = held[p.gpio], use = map[p.gpio];
    const set = async (message) => {
      if (!mine && (use || p.bus) && message.mode !== "release") {
        const what = use ? `This pin is wired to: ${use}.` : `This pin belongs to ${p.bus.toUpperCase()}. Its devices stop working until you release it${p.bus === "i2c" || p.bus === "uart" ? " and may need a reboot" : ""}.`;
        if (!await confirm(`Control GPIO ${p.gpio}?`, what + " Parts may move.", "Control it", true)) return;
      }
      await attempt(async () => {
        const r = await hw({ cmd: "pin", pin: p.gpio, ...message });
        if (message.mode === "release") delete held[p.gpio]; else held[p.gpio] = { ...message, value: r.value };
        spin();
        if (message.mode === "release") await readPins(); else drawPins();
      });
    };
    const text = mine ? { in: "Input", out: "Output", pwm: "PWM" }[mine.mode] + ", " + (mine.mode === "pwm" ? Math.round(mine.value * 100) + " %" : mine.value ? "high" : "low")
      : now ? ({ in: "Input", out: "Output", alt: now.note || "Special function", none: "Not in use" }[now.func]) + (now.level ? ", " + (now.level === "hi" ? "high" : "low") : "") + (now.pull ? ", pull-" + now.pull : "") : "Unknown";
    const duty = h("input", { type: "range", min: 0, max: 100, value: mine?.mode === "pwm" ? Math.round(mine.value * 100) : 0, "aria-label": "PWM in percent", onchange: () => set({ mode: "pwm", value: +duty.value, frequency: 800 }) });
    return h("div.pinbox", h("div", h("h3", `GPIO ${p.gpio} · pin ${p.pin}`), h("p.small.dim", [use, p.func, p.also].filter(Boolean).join(" · ") || "Free"), h("p", { style: "margin-top:4px" }, text)),
      h("div.row", h("button", { onclick: () => set({ mode: "out", value: 1 }) }, "Set high"), h("button", { onclick: () => set({ mode: "out", value: 0 }) }, "Set low"),
        h("button", { onclick: () => set({ mode: "in", pull: "up" }) }, "Input, pull-up"), h("button", { onclick: () => set({ mode: "in", pull: "down" }) }, "Input, pull-down")),
      h("label.field", h("span", "PWM, 800 Hz"), duty), mine ? h("div", h("button", { onclick: () => set({ mode: "release" }) }, "Release pin")) : null);
  }

  // --- motors, servo, kicker ---
  const speeds = {};
  const spin = () => { spinning = Object.values(speeds).some(Boolean) || Object.values(held).some((p) => p.mode === "pwm" && p.value > 0); };
  let resetMotors = [];
  function drawMotors() {
    resetMotors = [];
    const motorPins = constant("MOTOR_PINS"), c = data.config;
    const motor = (key, name, pair, flip) => {
      const out = h("output", "0 %"), slider = h("input", { type: "range", min: -100, max: 100, step: 5, value: 0, "aria-label": name + " speed" });
      let sending = false, wanted = null;
      const reset = () => { slider.value = 0; out.textContent = "0 %"; speeds[key] = 0; };
      async function go() {
        const v = Math.abs(+slider.value) < 5 ? 0 : +slider.value;
        out.textContent = v + " %";
        wanted = v;
        if (sending) return;
        sending = true;
        while (wanted !== null) {
          const speed = wanted;
          wanted = null;
          speeds[key] = speed;
          spin();
          try { await hw({ cmd: "motor", pins: pair, switch: flip, speed }); } catch (e) { toast(e.message, true); reset(); spin(); }
        }
        sending = false;
      }
      slider.addEventListener("input", go);
      resetMotors.push(reset);
      return h("div.motor", h("div", h("div", name), h("div.small.dim", "GPIO " + pair.join(", "))), h("div.grow", slider), out,
        h("div.row", { style: "gap:6px;flex-wrap:nowrap" }, h("button", { title: "Change direction", "aria-label": "Change direction of " + name, onclick: () => { slider.value = -slider.value; go(); } }, "⇄"), h("button", { onclick: () => { slider.value = 0; go(); } }, "Stop")));
    };
    const items = [h("h2", "Motors and actuators"), h("p.small.dim", "Lift the wheels off the ground first. Motors stop when this page loses its connection.")];
    if (motorPins.length === 8) c.motorNames.forEach((name, i) => items.push(motor("m" + i, name, motorPins.slice(i * 2, i * 2 + 2), c.motorFlip[i])));
    if (constant("DRIBBLER_PIN").length === 2) items.push(motor("dribbler", "Dribbler", constant("DRIBBLER_PIN"), false));
    if (items.length === 2) items.push(h("p.empty", "No motor pins were found. Set them in Settings."));
    const [servo] = constant("SERVO_PIN");
    if (servo !== undefined) {
      const low = data.constants?.MIN_ANGLE ?? 0, high = data.constants?.MAX_ANGLE ?? 180, out = h("output", "– °");
      const slider = h("input", { type: "range", min: low, max: high, value: data.constants?.MID_ANGLE ?? low, "aria-label": "Camera servo angle",
        oninput: () => { out.textContent = slider.value + " °"; }, onchange: () => attempt(() => hw({ cmd: "servo", pin: servo, angle: +slider.value })) });
      items.push(h("div.motor", h("div", h("div", "Camera servo"), h("div.small.dim", `GPIO ${servo}, ${low} to ${high} °`)), h("div.grow", slider), out, h("span")));
    }
    const [kicker] = constant("KICKER_PIN");
    if (kicker !== undefined) {
      const kick = h("button.stop", { disabled: true, onclick: () => attempt(async () => { kick.disabled = true; note.textContent = "Not armed"; await hw({ cmd: "kick", pin: kicker }); toast("Kicked"); }) }, "Kick");
      const note = h("span.small.dim", "Not armed");
      let clock = 0;
      const disarm = () => { clearInterval(clock); kick.disabled = true; note.textContent = "Not armed"; };
      const arm = h("button", { onclick: () => attempt(async () => {
        const r = await hw({ cmd: "arm", pin: kicker }), ready = Date.now() + r.wait * 1000 + 100;
        clearInterval(clock);
        const tick = () => {
          const left = Math.ceil((ready - Date.now()) / 1000);
          note.textContent = left > 0 ? `Charging, ${left} s` : "Ready. Keep clear of the kicker";
          kick.disabled = left > 0;
          if (left < -58) disarm();
        };
        clock = setInterval(tick, 500);
        tick();
      }) }, "Arm");
      later(() => clearInterval(clock));
      resetMotors.push(disarm);
      items.push(h("div.row.between", { style: "padding-top:10px" }, h("div", h("div", "Kicker"), h("div.small.dim", "GPIO " + kicker)), h("div.row", note, arm, kick)));
    }
    motorBox.replaceChildren(...items);
  }
  const allOff = () => { resetMotors.forEach((f) => f()); for (const k of Object.keys(speeds)) speeds[k] = 0; spinning = false; };
  later(on("stopall", allOff));
  later(on("released", () => { allOff(); active = false; for (const k of Object.keys(held)) delete held[k]; if (!closed && !state.run.running) readPins(); }));
  later(on("hw", (m) => {
    if (m.event === "deadman") { allOff(); for (const [k, p] of Object.entries(held)) if (p.mode !== "in") held[k].value = 0; drawPins(); toast("The connection was slow, so everything was stopped", true); }
    if (m.event === "serial") serialText(m);
  }));

  // --- devices ---
  let serialText = () => {}, stopReading = () => {};
  async function scan() {
    if (state.run.running) return;
    stopReading();
    deviceBox.replaceChildren(h("h2", "Connected devices"), h("p.empty", "Looking for devices…"));
    const s = await attempt(() => post("scan"));
    if (closed) return;
    camera.setDevices(s?.devices.filter((d) => d.bus === "camera") || [], data);
    const groups = { i2c: "I2C", camera: "Cameras", serial: "Serial", usb: "USB" };
    deviceBox.replaceChildren(h("div.row.between", h("div", h("h2", "Connected devices"), s ? h("p.small.dim", "Checked at " + s.time) : null), h("button", { onclick: scan }, "Check again")),
      ...(s?.notes || []).map((n) => h("div.notice.small", { style: "margin-top:10px" }, n)),
      ...(s?.devices.length ? Object.entries(groups).flatMap(([bus, title]) => {
        const list = s.devices.filter((d) => d.bus === bus);
        return list.length ? [h("h3.dim", { style: "margin-top:16px" }, title), h("div", list.map(device))] : [];
      }) : [h("p.empty", "No devices were found.")]));
  }
  function device(d) {
    const extra = h("div");
    const programs = (data.config.matches?.[d.kind] || []).filter((p) => data.files.some((f) => f.path === p));
    const buttons = [];
    if (READABLE.includes(d.kind)) buttons.push(h("button", { onclick: (e) => readSensor(d, extra, e.currentTarget) }, "Live values"));
    if (d.kind === "serial") buttons.push(h("button", { onclick: (e) => readSerial(d, extra, e.currentTarget) }, "Show data"));
    if (d.bus === "camera") buttons.push(h("button", { onclick: () => camera.show(d) }, "Open camera"));
    return h("div.device", h("div.row.between", h("div", h("div.title", d.name), h("div.small.dim", d.where)), h("div.row", buttons)),
      programs.length ? h("p.small", { style: "margin-top:5px" }, h("span.dim", "Run: "), programs.flatMap((p, i) => [i ? ", " : "", h("a", { href: "#runner?file=" + encodeURIComponent(p) }, p.split("/").pop())])) : null, extra);
  }
  function readSensor(d, box, button) {
    if (box.firstChild) { stopReading(); return; }
    stopReading();
    let going = true;
    button.textContent = "Stop";
    box.replaceChildren(h("p.small.dim", { style: "margin-top:8px" }, d.kind === "mpu6050" ? "Calibrating. Keep the robot still for 2 seconds…" : "Reading…"));
    stopReading = () => { going = false; box.replaceChildren(); button.textContent = "Live values"; stopReading = () => {}; };
    const stopThis = stopReading;
    (async () => {
      while (going && !closed) {
        try {
          const r = await hw({ cmd: "sensor", kind: d.kind, bus: d.i2cBus, address: d.address });
          if (going) box.replaceChildren(h("div.values", r.values.map(([name, v, unit]) => h("div", h("b", `${v} ${unit}`), h("span", name)))));
        } catch (e) { if (going) { toast(e.message, true); stopThis(); } return; }
        await new Promise((r) => setTimeout(r, 200));
        while (document.hidden && going) await new Promise((r) => setTimeout(r, 1000));
      }
    })();
  }
  function readSerial(d, box, button) {
    if (box.firstChild) { stopReading(); return; }
    stopReading();
    const speed = h("select", { "aria-label": "Speed" }, [9600, 19200, 38400, 57600, 115200, 230400, 460800, 921600].map((b) => h("option", { selected: b === (data.constants?.SERIAL_FREQUENCY || 115200) }, String(b))));
    const text = h("div.serial"), line = h("input", { placeholder: "Send a line", "aria-label": "Send a line" });
    const start = () => attempt(() => hw({ cmd: "serial_open", port: d.port, baud: +speed.value }));
    speed.addEventListener("change", start);
    button.textContent = "Stop";
    box.replaceChildren(text, h("form.row", { style: "margin-top:8px", onsubmit: (e) => { e.preventDefault(); attempt(() => hw({ cmd: "serial_write", text: line.value + "\n" })); line.value = ""; } }, h("div.grow", line), h("div", speed), h("button", "Send")));
    serialText = (m) => {
      if (m.error) { toast(m.error, true); return; }
      text.textContent = (text.textContent + m.text).slice(-20000);
      text.scrollTop = text.scrollHeight;
    };
    stopReading = () => { serialText = () => {}; box.replaceChildren(); button.textContent = "Show data"; stopReading = () => {}; if (active) post("hw", { cmd: "serial_close" }).catch(() => {}); };
    start();
  }
  later(() => stopReading());

  // --- run mode ---
  let wasRunning = null;
  function mode() {
    const r = state.run.running;
    if (r === wasRunning) return;
    wasRunning = r;
    paused.hidden = !r;
    tools.hidden = r;
    if (r) { stopReading(); camera.close(); allOff(); active = false; stats.replaceChildren(); stats.hidden = true; } else { stats.hidden = false; refresh(); load(); }
  }
  async function load() {
    data ||= await attempt(() => get("runner/tree")) || await attempt(async () => ({ files: [], models: [], constants: {}, config: (await get("config")).config }));
    if (closed || !data) return;
    const all = await (await fetch("pinouts.json")).json();
    layout = all[data.config.piModel] || Object.values(all).find((m) => m.match.some((t) => state.session.model.includes(t))) || all.pi4;
    drawPins();
    drawMotors();
    await readPins();
    await scan();
  }
  later(on("run", mode));
  mode();
  return () => { closed = true; cleanups.forEach((f) => f()); };
}
