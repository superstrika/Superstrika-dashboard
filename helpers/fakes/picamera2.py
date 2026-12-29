"""Stand-in for picamera2 with a Camera Module 3, used by --fake only."""
import time
import types

import cv2

import fakecv

controls = types.SimpleNamespace()


class _Request:
    def __init__(self, camera):
        self.camera = camera

    def make_array(self, name):
        return self.camera.capture_array()

    def get_metadata(self):
        return {"LensPosition": self.camera.values.get("LensPosition", 1.0)}

    def release(self):
        pass


class Picamera2:
    sensor_resolution = (4608, 2592)
    camera_controls = {
        "ScalerCrop": ((0, 0, 64, 64), (0, 0, 4608, 2592), (0, 0, 4608, 2592)),
        "LensPosition": (0.0, 32.0, 1.0), "AwbEnable": (False, True, None), "AeEnable": (False, True, None),
        "ColourGains": (0.0, 32.0, None), "ExposureTime": (26, 220417486, None),
        "AnalogueGain": (1.12, 16.0, None), "ExposureValue": (-8.0, 8.0, 0.0),
        "Brightness": (-1.0, 1.0, 0.0), "Contrast": (0.0, 32.0, 1.0),
        "Saturation": (0.0, 32.0, 1.0), "Sharpness": (0.0, 16.0, 1.0),
    }

    def __init__(self, camera_num=0):
        self.size, self.values = (640, 640), {}
        self.preview_configuration = types.SimpleNamespace(main=types.SimpleNamespace(size=None, format=None))

    def create_preview_configuration(self, main=None, raw=None):
        return main

    def align_configuration(self, config):
        pass

    def configure(self, config):
        if isinstance(config, dict):
            self.size = config["size"]

    def start(self):
        pass

    def set_controls(self, values):
        self.values.update(values)

    def capture_request(self):
        return _Request(self)

    def capture_array(self):
        time.sleep(1 / 30)
        x, y, w, h = (v // 4 for v in self.values.get("ScalerCrop", (0, 0, 4608, 2592)))
        frame = cv2.resize(fakecv.scene(1152, 648)[y:y + h, x:x + w], self.size)
        blur = int(abs(self.values.get("LensPosition", 1.0) - 12)) | 1
        frame = cv2.GaussianBlur(frame, (blur, blur), 0)
        brightness = self.values.get("Brightness", 0)
        return cv2.convertScaleAbs(frame, beta=max(0, brightness) * 255) if brightness > 0 else frame

    def close(self):
        pass
