// Takes photos for training the model, and hands them over as one zip.
import { h, get, post, attempt, toast, confirm, on, state } from "./app.js";
import { cameraPanel } from "./camera.js";

const size = (bytes) => bytes < 1e6 ? Math.ceil(bytes / 1000) + " kB" : bytes < 1e9 ? (bytes / 1e6).toFixed(1) + " MB" : (bytes / 1e9).toFixed(2) + " GB";

export function open(root) {
  const cleanups = [], later = (fn) => cleanups.push(fn);
  let closed = false, cameras = [], current = -1, photos = [], thumbs = [], busy = false, waiting = 0, saved = null;

  const quality = h("select", { "aria-label": "Photo size of the Pi camera", onchange: () => { localStorage.setItem("capture:size", quality.value); quality.blur(); if (cameras[current]?.kind === "camera-pi") camera.restart(); } },
    [[2592, "2592 × 2592 (full)"], [1296, "1296 × 1296"], [640, "640 × 640"]].map(([v, t]) => h("option", { value: v, selected: String(v) === localStorage.getItem("capture:size") }, t)));
  const camera = cameraPanel(later, () => ({ size: +quality.value }));
  const choices = h("div.row", { role: "group", "aria-label": "Camera" });
  const take = h("button.primary.shutter", { onclick: () => { take.blur(); shoot(); } }, "Capture");
  const count = h("h2"), note = h("p.small.dim"), strip = h("div.thumbs");
  const download = h("button.primary", { onclick: fetchZip }, "Download and delete"), again = h("button", { hidden: true, onclick: () => save() }, "Save the last zip again");
  const wipe = h("button.danger", { onclick: async () => {
    if (await confirm("Delete all photos?", `${photos.length} photos on the Pi are deleted without a download. This cannot be undone.`, "Delete all", true)) { await remove(photos.map((p) => p.name)); }
  } }, "Delete all");
  const paused = h("div.notice", { hidden: true }, "A program is running, so the cameras and downloads are paused. ", h("a", { href: "#runner" }, "Go to the program"));
  const start = h("div"), key = (name, text) => h("span", h("kbd", name), " " + text);
  const tools = h("div.stack",
    h("div.panel.stack", h("div.row.between", choices, h("div.row", h("label.row.small.dim", "Pi photo size", h("div", quality)), take)),
      h("div.legend", key("Enter", "Capture"), h("span", h("kbd", "1"), " to ", h("kbd", "9"), " Choose a camera"), key("Backspace", "Delete the last photo")),
      h("div.row.between.photos", h("div", count, note), h("div.row", again, wipe, download))),
    start, camera.el,
    strip);
  root.append(h("div", h("h1", "Capture"), h("p.dim.small", "Take photos to train the ball and goal model. A photo shows exactly the picture below, without boxes or lines.")), paused, tools);

  // --- photos ---
  function draw() {
    const bytes = photos.reduce((sum, p) => sum + p.bytes, 0);
    count.textContent = photos.length === 1 ? "1 photo on the Pi" : `${photos.length} photos on the Pi`;
    note.textContent = photos.length ? size(bytes) : "Photos stay on the Pi until you download them.";
    download.disabled = wipe.disabled = !photos.length || busy;
    const there = new Set(photos.map((p) => p.name));
    thumbs = thumbs.filter((t) => there.has(t.name));
    strip.replaceChildren(...thumbs.slice(-24).reverse().map((t) => h("figure", h("img", { src: "data:image/jpeg;base64," + t.thumb, alt: t.name, title: `${t.name}, ${t.width} × ${t.height}, ${size(t.bytes)}` }),
      h("button", { "aria-label": "Delete " + t.name, title: "Delete this photo", disabled: busy, onclick: () => remove([t.name]) }, "×"))));
  }
  async function refresh() {
    const r = await attempt(() => get("capture"));
    if (r) { photos = r.photos; draw(); }
  }
  async function remove(names) {
    if (busy) return;
    const r = await attempt(() => post("capture/delete", { names }));
    if (r) { photos = r.photos; draw(); }
  }
  async function shoot() {
    if (!camera.ready() || state.run.running) { toast("Wait for the camera picture first", true); return; }
    if (waiting > 2) return; // the Pi is still saving the last ones
    waiting++;
    const r = await attempt(() => post("camera/command", { cmd: "capture" }));
    waiting--;
    if (!r || closed) return;
    photos.push({ name: r.photo.name, bytes: r.photo.bytes });
    thumbs.push(r.photo);
    camera.picture.classList.add("flash");
    setTimeout(() => camera.picture.classList.remove("flash"), 120);
    draw();
  }

  // --- download: the photos are deleted only after the whole zip has arrived here ---
  function save() {
    h("a", { href: saved.url, download: saved.name }).click();
  }
  async function fetchZip() {
    if (busy) return;
    busy = true;
    draw();
    await attempt(async () => {
      const total = photos.reduce((sum, p) => sum + p.bytes, 0);
      const response = await fetch("api/capture/zip");
      if (!response.ok) throw new Error((await response.json()).error);
      const reader = response.body.getReader();
      let parts = [], got = 0, pending = 0, blob = new Blob([], { type: "application/zip" });
      try {
        for (;;) {
          const { done, value } = await reader.read();
          if (done) break;
          parts.push(value);
          got += value.length;
          pending += value.length;
          // Blobs may live on the disk, arrays always fill the memory.
          if (pending > 32e6) { blob = new Blob([blob, ...parts], { type: blob.type }); parts = []; pending = 0; }
          download.textContent = `Downloading, ${Math.min(99, Math.floor(100 * got / total))} %`;
        }
      } catch { throw new Error("The download stopped early. All photos are still on the Pi"); }
      blob = new Blob([blob, ...parts], { type: blob.type });
      if (saved) URL.revokeObjectURL(saved.url);
      saved = { url: URL.createObjectURL(blob), name: response.headers.get("Content-Disposition").match(/"(.+)"/)[1] };
      save();
      again.hidden = false;
      const r = await post("capture/delete", { batch: response.headers.get("X-Batch") });
      const before = photos.length;
      photos = r.photos;
      toast(`${before - photos.length} photos were downloaded and deleted from the Pi`);
    });
    busy = false;
    download.textContent = "Download and delete";
    if (closed) { forget(); return; }
    draw();
  }
  const forget = () => { if (saved) setTimeout(URL.revokeObjectURL, 60000, saved.url); saved = null; };
  later(() => { if (!busy) forget(); });
  const warn = (e) => { if (busy) e.preventDefault(); };
  addEventListener("beforeunload", warn);
  later(() => removeEventListener("beforeunload", warn));

  // --- cameras ---
  function choose(i) {
    if (!cameras[i] || i === current) return;
    current = i;
    drawChoices();
    camera.show(cameras[i]);
  }
  function drawChoices() {
    choices.replaceChildren(...cameras.map((c, i) => h("button" + (i === current ? ".chosen" : ""), { "aria-pressed": String(i === current), onclick: (e) => { e.currentTarget.blur(); choose(i); } }, h("kbd", String(i + 1)), c.name)));
  }
  async function find() {
    start.replaceChildren(h("p.empty", "Looking for cameras…"));
    const s = await attempt(() => post("scan"));
    if (closed) return;
    cameras = (s?.devices || []).filter((d) => d.bus === "camera");
    current = -1;
    drawChoices();
    start.replaceChildren(...(cameras.length ? [] : [h("div.notice", "No camera was found. ", h("button", { onclick: find }, "Look again"))]));
    take.disabled = !cameras.length;
    choose(0);
  }

  // --- keys ---
  const keys = (e) => {
    const at = e.target;
    if (e.repeat || e.ctrlKey || e.metaKey || e.altKey || tools.hidden || document.querySelector("dialog[open]")) return;
    // Sliders and check boxes do not use Enter, but text fields, lists, links and focused buttons do.
    const typing = at.closest?.("textarea, select, input:not([type=range]):not([type=checkbox])");
    if (typing) return;
    if (e.key === "Enter" && !at.closest?.("button, a")) shoot();
    else if (/^[1-9]$/.test(e.key)) choose(+e.key - 1);
    else if (e.key === "Backspace") { if (thumbs.length) remove([thumbs.at(-1).name]); } else return;
    e.preventDefault();
  };
  addEventListener("keydown", keys);
  later(() => removeEventListener("keydown", keys));

  let wasRunning = null;
  function mode() {
    const r = state.run.running;
    if (r === wasRunning) return;
    wasRunning = r;
    paused.hidden = !r;
    tools.hidden = r;
    if (r) camera.close(); else { refresh(); find(); }
  }
  later(on("run", mode));
  mode();
  return () => { closed = true; cleanups.forEach((f) => f()); };
}
