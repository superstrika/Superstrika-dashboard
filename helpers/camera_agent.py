"""Live camera view, camera controls and live model test for the Info page.

Options arrive as one JSON argument, commands as JSON lines on stdin, answers as JSON lines on
stdout. Pictures go through the same socket as the Runner's live preview (preview.py).
Runs only while the camera panel is open.
"""
import base64
import datetime
import json
import math
import os
import queue
import re
import shutil
import subprocess
import sys
import threading
import time

out = os.fdopen(os.dup(1), "w", buffering=1, encoding="utf-8")
os.dup2(2, 1)  # ultralytics and the robot code print to stdout

import cv2

import preview
import robotpkg

MIN_CROP = 300  # sensor pixels, as in robot/calibration/focus_tuner.py
VIEW = 640
MIN_FREE = 500 * 1000 * 1000  # bytes to leave on the SD card when saving photos

# Picamera2 controls worth showing, with a label and a slider step.
PI_CONTROLS = {
    "LensPosition": ("Focus", 0.1), "ExposureTime": ("Exposure time (µs)", 100),
    "AnalogueGain": ("Gain", 0.1), "ExposureValue": ("Exposure offset", 0.1),
    "Brightness": ("Brightness", 0.01), "Contrast": ("Contrast", 0.05),
    "Saturation": ("Saturation", 0.05), "Sharpness": ("Sharpness", 0.1),
}
USB_CONTROLS = {
    "focus_automatic_continuous": "Autofocus", "focus_auto": "Autofocus", "focus_absolute": "Focus",
    "white_balance_automatic": "Automatic white balance", "white_balance_temperature_auto": "Automatic white balance",
    "white_balance_temperature": "White balance (K)", "auto_exposure": "Automatic exposure",
    "exposure_auto": "Automatic exposure", "exposure_time_absolute": "Exposure time", "exposure_absolute": "Exposure time",
    "brightness": "Brightness", "contrast": "Contrast", "saturation": "Saturation", "gain": "Gain",
    "sharpness": "Sharpness", "gamma": "Gamma", "backlight_compensation": "Backlight compensation",
}
# The camera refuses these ("Permission denied") while their automatic control is on.
USB_AUTOMATIC = {
    "focus_absolute": ("focus_automatic_continuous", "focus_auto"),
    "white_balance_temperature": ("white_balance_automatic", "white_balance_temperature_auto"),
    "exposure_time_absolute": ("auto_exposure", "exposure_auto"),
    "exposure_absolute": ("auto_exposure", "exposure_auto"),
}
EXPOSURE_MODES = ("auto_exposure", "exposure_auto")  # a menu: 1 is manual, and most cameras have one other choice
EXPOSURE_MANUAL = 1


def send(**message):
    try:
        out.write(json.dumps(message) + "\n")
    except (BrokenPipeError, ValueError):
        os._exit(0)


def clamp(value, low, high):
    return max(low, min(high, value))


def squareCrop(crop, area):
    """Keeps a square (x, y, side) inside area (x, y, w, h). None gives the largest centered one."""
    areaX, areaY, areaW, areaH = area
    largest = min(areaW, areaH)
    if not crop:
        return [areaX + (areaW - largest) // 2, areaY + (areaH - largest) // 2, largest]
    side = int(clamp(crop[2], min(MIN_CROP, largest), largest))
    return [int(clamp(crop[0], areaX, areaX + areaW - side)), int(clamp(crop[1], areaY, areaY + areaH - side)), side]


def startFocus(options):
    value = options.get("lensPosition")
    return 20.0 if value is None else float(value)  # 0 is a real value: infinity


class PiCamera:
    name = "Pi camera"

    def __init__(self, options):
        from picamera2 import Picamera2
        self.cam = Picamera2(camera_num=options["index"])
        # Photos are taken from the same stream as the view, so a photo is exactly what was shown.
        self.size = int(clamp(options.get("size") or VIEW, VIEW, min(self.cam.sensor_resolution))) // 2 * 2
        self.cam.configure(self.cam.create_preview_configuration(
            main={"size": (self.size, self.size), "format": "RGB888"}, raw={"size": self.cam.sensor_resolution}))
        self.limits = self.cam.camera_controls
        self.area = tuple(self.limits["ScalerCrop"][1])
        self.crop = squareCrop(options.get("crop"), self.area)
        self.cam.start()
        start = {}
        if "LensPosition" in self.limits:
            low, high, _ = self.limits["LensPosition"]
            start = {"AfMode": 0, "LensPosition": float(clamp(startFocus(options), low, high))}
        self.focus = start.get("LensPosition")
        self.cam.set_controls(dict(start, ScalerCrop=self._area()))
        self.reported = None

    def _area(self):
        return self.crop[0], self.crop[1], self.crop[2], self.crop[2]

    def controls(self):
        result = []
        if "AwbEnable" in self.limits:
            result.append({"name": "AwbEnable", "label": "Automatic white balance", "kind": "switch", "value": True})
            result.append({"name": "RedGain", "label": "White balance: red", "kind": "slider",
                           "min": 0.5, "max": 5, "step": 0.05, "value": 2.0, "needsOff": "AwbEnable"})
            result.append({"name": "BlueGain", "label": "White balance: blue", "kind": "slider",
                           "min": 0.5, "max": 5, "step": 0.05, "value": 2.0, "needsOff": "AwbEnable"})
        if "AeEnable" in self.limits:
            result.append({"name": "AeEnable", "label": "Automatic exposure", "kind": "switch", "value": True})
        for name, (label, step) in PI_CONTROLS.items():
            if name not in self.limits:
                continue
            low, high, default = self.limits[name]
            if name == "ExposureTime":
                low, high = max(low, 100), min(high, 100000)
            value = self.focus if name == "LensPosition" else default
            item = {"name": name, "label": label, "kind": "slider", "min": low, "max": high, "step": step,
                    "value": value if value is not None else low}
            if name in ("ExposureTime", "AnalogueGain"):
                item["needsOff"] = "AeEnable"
            result.append(item)
        return result

    def set(self, name, value, everything):
        if name in ("AwbEnable", "RedGain", "BlueGain"):
            if everything.get("AwbEnable", True):
                self.cam.set_controls({"AwbEnable": True})
            else:
                self.cam.set_controls({"AwbEnable": False, "ColourGains": (
                    float(everything.get("RedGain", 2)), float(everything.get("BlueGain", 2)))})
        elif name == "AeEnable":
            self.cam.set_controls({"AeEnable": bool(value)})
        elif name in PI_CONTROLS and name in self.limits:
            low, high, _ = self.limits[name]
            value = clamp(value, low, high)
            if name == "LensPosition":
                self.focus = float(value)
            self.cam.set_controls({name: int(value) if name == "ExposureTime" else float(value)})
        else:
            raise ValueError(f"This camera has no control named {name}")

    def setCrop(self, crop):
        self.crop = squareCrop(crop, self.area)
        self.cam.set_controls({"ScalerCrop": self._area()})

    def read(self):
        request = self.cam.capture_request()
        try:
            frame = request.make_array("main").copy()
            self.reported = request.get_metadata().get("LensPosition")
        finally:
            request.release()
        return frame

    def photo(self, frame):
        """Enlarging a small crop adds no detail, only bytes."""
        side = min(self.size, self.crop[2])
        return cv2.resize(frame, (side, side), interpolation=cv2.INTER_AREA) if side < self.size else frame

    def close(self):
        self.cam.close()


class UsbCamera:
    name = "USB camera"

    def __init__(self, options):
        self.index = options["index"]
        self.cam = cv2.VideoCapture(self.index)
        if not self.cam.isOpened():
            raise RuntimeError(f"Could not open camera {self.index}. Another program may be using it.")
        self.cam.set(cv2.CAP_PROP_BUFFERSIZE, 1)
        width, height = (int(self.cam.get(p)) for p in (cv2.CAP_PROP_FRAME_WIDTH, cv2.CAP_PROP_FRAME_HEIGHT))
        self.area = (0, 0, width, height)
        self.crop = squareCrop(options.get("crop"), self.area)
        self.focus = self.reported = None
        self.needsOff = {}  # control -> the automatic control that locks it
        self.automaticExposure = 3

    def _v4l2(self, *arguments):
        if os.environ.get("SSC_FAKE"):
            import fakecv
            return fakecv.v4l2(*arguments)
        return subprocess.run(["v4l2-ctl", "-d", f"/dev/video{self.index}", *arguments],
                              capture_output=True, text=True, timeout=3)

    def controls(self):
        try:
            text = self._v4l2("--list-ctrls").stdout
        except (OSError, subprocess.SubprocessError):
            return []
        result = parseV4l2(text)
        self.needsOff = {c["name"]: c["needsOff"] for c in result if "needsOff" in c}
        self.automaticExposure = next((c["automatic"] for c in result if "automatic" in c), 3)
        return result

    def set(self, name, value, everything):
        if name not in USB_CONTROLS:
            raise ValueError(f"Unknown control {name}")
        if everything.get(self.needsOff.get(name)):
            return  # locked now; it is sent when the automatic control is switched off
        if name in EXPOSURE_MODES:
            self._write(name, self.automaticExposure if value else EXPOSURE_MANUAL)
        else:
            self._write(name, value)
        if not value:
            for locked, automatic in self.needsOff.items():
                if automatic == name:
                    self._write(locked, everything[locked])

    def _write(self, name, value):
        result = self._v4l2(f"--set-ctrl={name}={int(value)}")
        if result.returncode or result.stderr.strip():
            raise RuntimeError(result.stderr.strip() or "The camera did not accept this value")

    def setCrop(self, crop):
        self.crop = squareCrop(crop, self.area)

    def read(self):
        ok, frame = self.cam.read()
        if not ok:
            raise RuntimeError("The camera stopped sending pictures")
        x, y, side = self.crop
        return frame[y:y + side, x:x + side]

    def photo(self, frame):
        return frame

    def close(self):
        self.cam.release()


def parseV4l2(text):
    result = []
    for line in text.splitlines():
        match = re.match(r"\s*(\w+)\s+0x\w+ \((\w+)\)\s*:\s*(.*)", line)
        if not match or match.group(1) not in USB_CONTROLS:
            continue
        name, kind, rest = match.groups()
        values = {k: int(v) for k, v in re.findall(r"(\w+)=(-?\d+)", rest)}
        item = {"name": name, "label": USB_CONTROLS[name], "value": values.get("value", 0)}
        if kind == "bool":
            item["kind"] = "switch"
            item["value"] = bool(item["value"])
        elif name in EXPOSURE_MODES:
            modes = [m for m in (values.get("value"), values.get("default"), 3) if m not in (None, EXPOSURE_MANUAL)]
            item.update(kind="switch", value=item["value"] != EXPOSURE_MANUAL, automatic=modes[0])
        else:
            item.update(kind="slider", min=values.get("min", 0), max=values.get("max", 255),
                        step=values.get("step", 1) or 1)
        result.append(item)
    names = {c["name"] for c in result}
    for item in result:
        for automatic in USB_AUTOMATIC.get(item["name"], ()):
            if automatic in names:
                item["needsOff"] = automatic
    return result


class StandInServo:
    """calculateDistance() needs the tilt of the camera servo. This gives it one without moving anything."""

    def __init__(self, angle):
        self.angle = angle


def savePhoto(folder, kind, picture):
    """Saves a JPEG. It gets its final name only when it is complete, so a zip never holds half of one."""
    os.makedirs(folder, exist_ok=True)
    if shutil.disk_usage(folder).free < MIN_FREE:
        raise RuntimeError("The SD card is almost full. Download the photos first")
    ok, jpeg = cv2.imencode(".jpg", picture, [cv2.IMWRITE_JPEG_QUALITY, 95])
    if not ok:
        raise RuntimeError("The photo could not be converted to JPEG")
    name = f"{kind}_{datetime.datetime.now():%Y%m%d_%H%M%S_%f}.jpg"
    partial = os.path.join(folder, name + ".part")
    try:
        with open(partial, "wb") as f:
            f.write(jpeg.tobytes())
        os.replace(partial, os.path.join(folder, name))
    finally:
        if os.path.exists(partial):
            os.remove(partial)
    small = cv2.resize(picture, (160, 160), interpolation=cv2.INTER_AREA)
    _, thumb = cv2.imencode(".jpg", small, [cv2.IMWRITE_JPEG_QUALITY, 70])
    return {"name": name, "bytes": len(jpeg), "width": picture.shape[1], "height": picture.shape[0],
            "thumb": base64.b64encode(thumb.tobytes()).decode()}


def live(options, bridge, commands):
    camera = (PiCamera if options["kind"] == "pi" else UsbCamera)(options)
    controls = camera.controls()
    values = {c["name"]: c["value"] for c in controls}
    send(event="opened", mode="live", controls=controls, crop=camera.crop, area=camera.area, name=camera.name)
    lastInfo, frames = time.monotonic(), 0
    try:
        while True:
            photos = []
            while not commands.empty():
                m = commands.get()
                try:
                    if m["cmd"] == "capture":
                        photos.append(m)  # answered below, with the next picture
                        continue
                    if m["cmd"] == "set":
                        values[m["name"]] = m["value"]
                        camera.set(m["name"], m["value"], values)
                    elif m["cmd"] == "crop":
                        camera.setCrop(m.get("crop"))
                    send(id=m.get("id"), ok=True, crop=camera.crop)
                except Exception as e:
                    send(id=m.get("id"), ok=False, error=str(e))
            full = camera.read()
            for m in photos:
                try:
                    send(id=m.get("id"), ok=True, photo=savePhoto(options["captureDir"], options["kind"], camera.photo(full)))
                except Exception as e:
                    send(id=m.get("id"), ok=False, error=str(e))
            frame = full if full.shape[:2] == (VIEW, VIEW) else cv2.resize(full, (VIEW, VIEW))
            frames += 1
            bridge.show("camera", frame)
            now = time.monotonic()
            if now - lastInfo >= 0.5:
                sharpness = cv2.Laplacian(cv2.cvtColor(frame, cv2.COLOR_BGR2GRAY), cv2.CV_64F).var()
                send(event="info", sharpness=round(sharpness), fps=round(frames / (now - lastInfo), 1),
                     lensPosition=camera.reported, focus=camera.focus)
                lastInfo, frames = now, 0
            time.sleep(max(0.0, bridge.interval * 0.5))
    finally:
        camera.close()


def test(options, bridge, commands):
    """Runs the robot's own camera class, so the result is what the robot would see."""
    os.environ.setdefault("YOLO_AUTOINSTALL", "false")
    robotpkg.prepare(options["project"], options["package"])
    preview.patchCv2(bridge)
    servo = StandInServo(float(options.get("servoAngle") or 0))
    common = dict(modelPath=options["model"], cameraIndex=options["index"], showLiveFeed=True, servo=servo,
                  topCamera=bool(options.get("topCamera")), focalLength=float(options.get("focalLength") or 0))
    if not common["topCamera"] and common["focalLength"] <= 0:
        raise ValueError("Enter the focal length. Without it the robot code starts its calibration and waits.")
    if options["kind"] == "pi":
        crop = options.get("crop")
        camera = robotpkg.component(options["package"], "raspiCamera").RaspiCamera(
            lensPosition=float(startFocus(options)),
            scalerCrop=(crop[0], crop[1], crop[2], crop[2]) if crop else None, **common)
    else:
        camera = robotpkg.component(options["package"], "webcamera").WebCamera(**common)
    send(event="opened", mode="test", controls=[], name=type(camera).__name__)
    while True:
        while not commands.empty():
            m = commands.get()
            if m["cmd"] == "servoAngle":
                servo.angle = float(m["value"])
            send(id=m.get("id"), ok=True)
        start = time.monotonic()
        found = camera.getObjects()
        elapsed = time.monotonic() - start
        send(event="objects", fps=round(1 / max(elapsed, 1e-3), 1), objects={
            obj.name: None if v is None else {
                "distance": None if common["topCamera"] else round(v.distance, 1), "angle": round(v.angle, 1)}
            for obj, v in found.items() if v is None or math.isfinite(v.angle)})


def main():
    options = json.loads(sys.argv[1])
    if os.environ.get("SSC_FAKE"):
        import fakecv
        fakecv.install()
    bridge = preview.fromEnvironment()
    commands = queue.Queue()

    def listen():
        for line in sys.stdin:
            commands.put(json.loads(line))
        commands.put(None)
        os._exit(0)  # the dashboard went away; the kernel frees the camera
    threading.Thread(target=listen, daemon=True).start()
    try:
        (test if options["mode"] == "test" else live)(options, bridge, commands)
    except Exception as e:
        send(event="failed", error=f"{type(e).__name__}: {e}")
        time.sleep(0.1)
        os._exit(1)


if __name__ == "__main__":
    main()
