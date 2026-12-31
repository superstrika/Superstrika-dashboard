"""Draws a moving orange ball, and stands in for cv2.VideoCapture. Used by --fake only."""
import math
import time
import types

import cv2
import numpy as np


def scene(width, height):
    frame = np.full((height, width, 3), (60, 110, 45), np.uint8)
    unit = height // 12
    cv2.rectangle(frame, (width // 3, unit), (2 * width // 3, 3 * unit), (190, 90, 20), -1)
    cv2.line(frame, (0, height // 2), (width, height // 2), (230, 230, 230), max(1, unit // 8))
    x = int(width / 2 + width / 6 * math.sin(time.time()))
    cv2.circle(frame, (x, int(height * 0.68)), unit, (0, 120, 255), -1)
    return frame


class VideoCapture:
    def __init__(self, *a):
        self.next = time.time()

    def isOpened(self):
        return True

    def set(self, *a):
        return True

    def get(self, prop):
        return {cv2.CAP_PROP_FRAME_WIDTH: 640, cv2.CAP_PROP_FRAME_HEIGHT: 480}.get(prop, 0)

    def grab(self):
        return True

    def read(self):
        time.sleep(1 / 30)
        return True, scene(640, 480)

    def release(self):
        pass


V4L2 = """
User Controls
                     brightness 0x00980900 (int)    : min=-64 max=64 step=1 default=0 value=0
        white_balance_automatic 0x0098090c (bool)   : default=1 value=1
      white_balance_temperature 0x0098091a (int)    : min=2800 max=6500 step=1 default=4600 value=4600 flags=inactive
Camera Controls
                  auto_exposure 0x009a0901 (menu)   : min=0 max=3 default=3 value=3 (Aperture Priority Mode)
         exposure_time_absolute 0x009a0902 (int)    : min=1 max=5000 step=1 default=157 value=157 flags=inactive
"""
usb = {"white_balance_automatic": 1, "auto_exposure": 3}


def v4l2(*arguments):
    """Like a real camera, refuses a value whose automatic control is on."""
    name, _, value = arguments[0].removeprefix("--set-ctrl=").partition("=")
    if value:
        locked = {"white_balance_temperature": usb["white_balance_automatic"],
                  "exposure_time_absolute": usb["auto_exposure"] != 1}
        if locked.get(name):
            return types.SimpleNamespace(stdout="", stderr=f"{name}: Permission denied", returncode=255)
        if name == "auto_exposure" and int(value) not in (1, 3):
            return types.SimpleNamespace(stdout="", stderr=f"{name}: Invalid argument", returncode=255)
        usb[name] = int(value)
    return types.SimpleNamespace(stdout=V4L2, stderr="", returncode=0)


def install():
    cv2.VideoCapture = VideoCapture
