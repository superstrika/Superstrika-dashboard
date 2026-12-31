// Shared parts: server calls, live events, navigation, pop-ups. Each page is its own module with
// open(root, args) that returns a function to clean up.
import * as info from "./info.js";
import * as runner from "./runner.js";
import * as terminal from "./console.js";
import * as capture from "./capture.js";
import * as settings from "./settings.js";

const pages = {
  info: { title: "Info", page: info, icon: "M4 5h16v12H4zM9 21h6M12 17v4" },
  runner: { title: "Runner", page: runner, icon: "M7 4l13 8-13 8z" },
  console: { title: "Console", page: terminal, icon: "M4 6l6 6-6 6M12 18h8" },
  capture: { title: "Capture", page: capture, icon: "M4 8h4l2-3h4l2 3h4v11H4zM12 10a3.500 3.500 0 1 0 0 7 3.500 3.500 0 0 0 0-7" },
  settings: { title: "Settings", page: settings, icon: "M4 7h10M18 7h2M4 17h2M10 17h10M16 4.500v5M8 14.500v5" },
};

export const state = { run: { running: false, windows: [] }, session: null, page: "" };

// h("div.card", {onclick}, "text", child) makes an element.
export function h(tag, props, ...children) {
  if (props instanceof Node || typeof props !== "object" || Array.isArray(props)) { children.unshift(props); props = null; }
  const [name, ...classes] = tag.split(".");
  const el = document.createElement(name || "div");
  if (classes.length) el.className = classes.join(" ");
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className += " " + v;
    else if (k in el && k !== "list" && k !== "form") el[k] = v;
    else el.setAttribute(k, v === true ? "" : v);
  }
  el.append(...children.flat(3).filter((c) => c !== null && c !== undefined && c !== false));
  return el;
}

export function icon(path) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const p = document.createElementNS("http://www.w3.org/2000/svg", "path");
  for (const [k, v] of Object.entries({ d: path, fill: "none", stroke: "currentColor", "stroke-width": 1.8, "stroke-linecap": "round", "stroke-linejoin": "round" })) p.setAttribute(k, v);
  svg.append(p);
  return svg;
}

// --- server calls ---
export async function api(method, path, body) {
  let response;
  try {
    response = await fetch("api/" + path, { method, headers: body ? { "Content-Type": "application/json" } : {}, body: body ? JSON.stringify(body) : undefined });
  } catch { throw new Error("The dashboard did not answer. Is the Pi on and connected?"); }
  const data = await response.json().catch(() => ({}));
  if (response.status === 401 && path !== "login") { showLogin(); throw new Error("Log in first"); }
  if (!response.ok) throw Object.assign(new Error(data.error || "Something went wrong"), { fields: data.fields, status: response.status });
  return data;
}
export const get = (path) => api("GET", path);
export const post = (path, body = {}) => api("POST", path, body);

// attempt runs an action and shows its error.
export async function attempt(action) {
  try { return await action(); } catch (e) { toast(e.message, true); }
}

// --- live events ---
const listeners = new Map();
let source = null, follow = "";
export function on(name, fn) {
  if (!listeners.has(name)) listeners.set(name, new Set());
  listeners.get(name).add(fn);
  return () => listeners.get(name).delete(fn);
}
function emit(name, value) { for (const fn of [...(listeners.get(name) || [])]) fn(value); }

// connect opens the one event stream of this page. what: "run", "shell" or "" for no output.
export function connect(what = follow) {
  follow = what;
  source?.close();
  // A hidden tab keeps only the alerts.
  source = new EventSource("api/events?follow=" + (document.hidden ? "" : what));
  for (const name of ["run", "alert", "alerts", "dismissed", "output", "hw", "camera", "camerawindows", "released"]) {
    source.addEventListener(name, (e) => emit(name, JSON.parse(e.data)));
  }
  source.onopen = () => document.body.classList.remove("offline");
  source.onerror = () => {
    emit("offline");
    if (source.readyState === EventSource.CLOSED) setTimeout(() => state.session && get("session").then(() => connect()).catch(() => setTimeout(connect, 3000)), 2000);
  };
}
document.addEventListener("visibilitychange", () => {
  if (!state.session) return;
  if (!document.hidden && follow) emit("resync");
  connect();
});

// --- pop-ups ---
export function toast(text, bad) {
  const el = h("div.toast" + (bad ? ".bad" : ""), text), box = document.getElementById("toasts");
  [...box.children].find((old) => old.textContent === text)?.remove(); // the same message once is enough
  box.append(el);
  setTimeout(() => el.remove(), bad ? 7000 : 3000);
}

export function confirm(title, text, action, danger) {
  return new Promise((resolve) => {
    const box = h("dialog", {}, h("h2", title), h("p.dim", { style: "margin-top:8px" }, text),
      h("div.row", h("button", { onclick: () => box.close("") }, "Cancel"),
        h("button" + (danger ? ".stop" : ".primary"), { onclick: () => box.close("yes") }, action)));
    box.addEventListener("close", () => { box.remove(); resolve(box.returnValue === "yes"); });
    document.body.append(box);
    box.showModal();
  });
}

const alertBox = document.getElementById("alerts");
function showAlert(a) {
  document.getElementById("alert-" + a.id)?.remove();
  alertBox.append(h("div.alert" + (a.level === "warning" ? ".warning" : ""), { id: "alert-" + a.id }, h("h2", a.title + (a.count > 1 ? ` (${a.count} times)` : "")),
    h("p", { style: "margin-top:5px" }, a.text),
    h("p.small.dim", new Date(a.time).toLocaleString()),
    a.detail?.length ? h("pre", a.detail.join("\n")) : null,
    h("button", { onclick: () => attempt(() => post("alerts/dismiss", { id: a.id })) }, "Dismiss")));
}
on("alert", showAlert);
on("alerts", (list) => { alertBox.replaceChildren(); list.forEach(showAlert); });
on("dismissed", (id) => document.getElementById("alert-" + id)?.remove());

// --- frame ---
const app = document.getElementById("app");
let cleanUp = null, content = null, runChip = null;

function showLogin() {
  if (document.querySelector(".login")) return;
  cleanUp?.(); cleanUp = null; content = null;
  source?.close();
  state.session = null;
  alertBox.replaceChildren();
  const password = h("input", { type: "password", autocomplete: "current-password", required: true, id: "password" });
  const problem = h("p.problem", { role: "alert" });
  const button = h("button.primary", { style: "justify-content:center" }, "Log in");
  app.replaceChildren(h("div.login", h("form", {
    onsubmit: async (e) => {
      e.preventDefault();
      button.disabled = true;
      problem.textContent = "";
      try { await post("login", { password: password.value }); await begin(); } catch (err) { problem.textContent = err.message; password.select(); }
      button.disabled = false;
    },
  }, h("div.brand", { style: "padding:0" }, h("img", { src: "icon.svg", alt: "" }), "Superstrika Dashboard"),
    h("label.field", { htmlFor: "password" }, h("span", "Team password"), password), problem, button)));
  password.focus();
}

async function begin() {
  state.session = await get("session");
  state.run = state.session.run;
  document.title = state.session.hostname + " · Dashboard";
  runChip = h("a.chip", { href: "#runner", style: "text-decoration:none" });
  content = h("div");
  app.replaceChildren(h("div.shell",
    h("nav", { "aria-label": "Pages" }, h("div.brand", h("img", { src: "icon.svg", alt: "" }), "Superstrika"),
      Object.entries(pages).map(([key, p]) => h("a", { href: "#" + key, id: "nav-" + key }, icon(p.icon), p.title)),
      h("button.plain.bottom", { onclick: () => attempt(async () => { await post("logout"); showLogin(); }) }, "Log out")),
    h("main", h("div.top", h("span.host", state.session.hostname), state.session.fake ? h("span.tag", { style: "margin:0" }, "simulated") : null, h("span.space"), runChip,
      h("button.stop", { title: "Kills the running program and switches off all motor and kicker pins", onclick: stopAll }, "Stop all")), content)));
  showRun();
  route();
}

async function stopAll() {
  emit("stopall");
  await attempt(async () => { await post("stopall"); toast("Everything is stopped"); });
}

function showRun() {
  if (!runChip) return;
  const r = state.run;
  runChip.className = "chip" + (r.running ? " on" : r.failed ? " bad" : "");
  runChip.textContent = r.running ? (r.stopping ? "Stopping " : "Running ") + r.path.split("/").pop() : r.failed ? "Last program failed" : "No program running";
}
on("run", (r) => { state.run = r; showRun(); });

function route() {
  if (!content) return;
  const [name, ...rest] = location.hash.slice(1).split("?");
  const key = pages[name] ? name : "info";
  cleanUp?.();
  cleanUp = null;
  state.page = key;
  for (const k of Object.keys(pages)) document.getElementById("nav-" + k).toggleAttribute("aria-current", k === key);
  const root = h("div.stack");
  content.replaceChildren(root);
  connect({ runner: "run", console: "shell" }[key] || "");
  cleanUp = pages[key].page.open(root, new URLSearchParams(rest.join("?")));
}
addEventListener("hashchange", route);
begin().catch((e) => { if (e.message !== "Log in first") { app.replaceChildren(h("div.login", h("p", e.message))); setTimeout(() => location.reload(), 5000); } });
