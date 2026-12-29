"""Sends OpenCV windows to the dashboard instead of a desktop.

Only loaded when a live preview was asked for. imshow() never waits: a frame that comes too early,
that nobody watches, or that arrives while the last one is still being sent is dropped.

Wire format, program -> dashboard: 4 byte length, 1 byte name length, name, JPEG.
Dashboard -> program: lines "w1" / "w0" (someone is / is not watching) and "k<code>" (a key press).
"""
import collections
import os
import socket
import struct
import sys
import threading
import time


class Bridge:
    def __init__(self, sock, fps=5.0, quality=70):
        self.sock = sock
        self.interval = 1.0 / max(0.5, fps)
        self.quality = int(quality)
        self.watched = False
        self.keys = collections.deque(maxlen=32)
        self._keyReady = threading.Event()
        self._last = {}
        self._slot = None
        self._wake = threading.Event()
        threading.Thread(target=self._receive, daemon=True).start()
        threading.Thread(target=self._send, daemon=True).start()

    def _receive(self):
        pending = b""
        while True:
            try:
                data = self.sock.recv(256)
            except OSError:
                data = b""
            if not data:
                self.watched = False
                return
            pending += data
            *lines, pending = pending.split(b"\n")
            for line in lines:
                if line[:1] == b"w":
                    self.watched = line == b"w1"
                elif line[:1] == b"k":
                    self.keys.append(int(line[1:]))
                    self._keyReady.set()

    def _send(self):
        import cv2
        while True:
            self._wake.wait()
            self._wake.clear()
            name, frame = self._slot
            try:
                ok, jpeg = cv2.imencode(".jpg", frame, [cv2.IMWRITE_JPEG_QUALITY, self.quality])
                if ok:
                    self.sendJpeg(name, jpeg.tobytes())
            except OSError:
                self.watched = False
                return
            except Exception as e:  # a bad frame must not end the preview
                print(f"preview: {e}", file=sys.stderr)
            finally:
                self._slot = None

    def sendJpeg(self, name, jpeg):
        label = name.encode("utf-8")[:255]
        self.sock.sendall(struct.pack(">IB", 1 + len(label) + len(jpeg), len(label)) + label + jpeg)

    def show(self, name, frame):
        now = time.monotonic()
        if name not in self._last:
            # The first frame always goes out, so the dashboard learns that the window exists.
            pass
        elif not self.watched or now - self._last[name] < self.interval:
            return
        if self._slot is not None or frame is None:
            return
        self._last[name] = now
        self._slot = (name, frame.copy())
        self._wake.set()

    def waitKey(self, delay=0):
        if not self.keys:
            if delay is None or delay <= 0:
                while not self.keys:
                    self._keyReady.wait(0.5)
                    self._keyReady.clear()
            elif delay > 1:
                self._keyReady.wait(delay / 1000.0)
                self._keyReady.clear()
        return self.keys.popleft() if self.keys else -1


def fromEnvironment():
    fd = os.environ.pop("SSC_PREVIEW_FD", "")
    if not fd:
        return None
    sock = socket.socket(fileno=int(fd))
    sock.setblocking(True)
    os.set_inheritable(sock.fileno(), False)
    return Bridge(sock, float(os.environ.get("SSC_PREVIEW_FPS", 5)), int(os.environ.get("SSC_PREVIEW_QUALITY", 70)))


def patchCv2(bridge):
    import cv2

    def imshow(name, frame):
        # Two cameras may share one window name (hunterV2 does), so add the class that called us.
        owner = sys._getframe(1).f_locals.get("self")
        bridge.show(f"{name} - {type(owner).__name__}" if owner is not None else str(name), frame)

    cv2.imshow = imshow
    cv2.waitKey = lambda delay=0: bridge.waitKey(delay)
    cv2.waitKeyEx = cv2.waitKey
    cv2.pollKey = lambda: bridge.waitKey(1)
    cv2.getWindowProperty = lambda *a: 1.0
    for name in ("namedWindow", "destroyWindow", "destroyAllWindows", "resizeWindow", "moveWindow",
                 "setWindowProperty", "setWindowTitle"):
        setattr(cv2, name, lambda *a, **k: None)
