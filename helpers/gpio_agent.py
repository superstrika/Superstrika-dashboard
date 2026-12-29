"""Drives pins, motors, servo, kicker and sensors for the Info page.

JSON lines in on stdin, JSON lines out on stdout. Runs only while the Info page uses it.
Anything that turns (motors, PWM) stops when no message arrived for DEADMAN_SEC, and everything is
released when stdin closes or the page has been silent for IDLE_SEC.
"""
import json
import os
import sys
import threading
import time

import robotpkg

DEADMAN_SEC = 1.0
IDLE_SEC = 20.0
ARM_WINDOW_SEC = 60.0

# The drivers print() things; keep the real stdout for our own messages.
out = os.fdopen(os.dup(1), "w", buffering=1, encoding="utf-8")
os.dup2(2, 1)
outLock = threading.Lock()


def send(**message):
    with outLock:
        try:
            out.write(json.dumps(message) + "\n")
        except (BrokenPipeError, ValueError):
            pass


class Agent:
    def __init__(self, project, package):
        robotpkg.prepare(project, package)
        self.package = package
        self.lock = threading.RLock()  # motors, pins
        self.motors = {}
        self.pins = {}
        self.servos = {}
        self.kickers = {}
        self.sensors = {}
        self.serial = None
        self.lastMessage = time.monotonic()

    def component(self, name):
        return robotpkg.component(self.package, name)

    # --- pins ---
    def _free(self, *pins):
        for pin in pins:
            old = self.pins.pop(pin, None)
            if old:
                old.close()

    def _pwmFree(self, *pins):
        """Closes any motor or servo that owns one of these pins."""
        self._free(*pins)
        for key in [k for k in self.motors if set(k[:2]) & set(pins)]:
            self._closeMotor(key)
        for pin in pins:
            if pin in self.servos:
                self.servos.pop(pin).servo.close()
            if pin in self.kickers:
                self.kickers.pop(pin)["kicker"]._kicker.close()

    def do_pin(self, m):
        import gpiozero
        pin, mode = int(m["pin"]), m["mode"]
        with self.lock:
            current = self.pins.get(pin)
            if mode == "out" and isinstance(current, gpiozero.DigitalOutputDevice):
                current.value = 1 if m.get("value") else 0
            elif mode == "pwm" and isinstance(current, gpiozero.PWMOutputDevice) \
                    and current.frequency == int(m.get("frequency", 800)):
                current.value = self._duty(m)
            else:
                self._pwmFree(pin)
                if mode == "out":
                    self.pins[pin] = gpiozero.DigitalOutputDevice(pin, initial_value=bool(m.get("value")))
                elif mode == "pwm":
                    self.pins[pin] = gpiozero.PWMOutputDevice(
                        pin, initial_value=self._duty(m), frequency=int(m.get("frequency", 800)))
                elif mode == "in":
                    pull = {"up": True, "down": False}.get(m.get("pull"))
                    self.pins[pin] = gpiozero.DigitalInputDevice(
                        pin, pull_up=pull, active_state=True if pull is None else None)
                elif mode != "release":
                    raise ValueError(f"Unknown pin mode {mode}")
            device = self.pins.get(pin)
            level = None
            if device is not None:
                # With a pull-up, gpiozero reports "active" for a low pin. Show the real level.
                level = float(device.value)
                if mode == "in" and m.get("pull") == "up":
                    level = 1.0 - level
            return {"pin": pin, "mode": mode, "value": level}

    @staticmethod
    def _duty(m):
        return max(0.0, min(1.0, float(m.get("value", 0)) / 100.0))

    # --- motors ---
    def _closeMotor(self, key):
        motor = self.motors.pop(key)
        motor.stop()
        motor.mot1.close()
        motor.mot2.close()

    def do_motor(self, m):
        a, b = (int(p) for p in m["pins"])
        key = (a, b, bool(m.get("switch")))
        speed = max(-100.0, min(100.0, float(m["speed"])))
        with self.lock:
            if key not in self.motors:
                if speed == 0:
                    return {"speed": 0}
                self._pwmFree(a, b)
                self.motors[key] = self.component("motor").motor7046(a, b, switch=key[2])
            self.motors[key].speed = speed
        return {"speed": speed}

    def do_stop(self, m=None):
        with self.lock:
            for motor in self.motors.values():
                motor.stop()
            for pin, device in list(self.pins.items()):
                if hasattr(device, "off"):
                    device.off()
            for entry in self.kickers.values():
                entry["armed"] = 0
                entry["kicker"]._kicker.off()
        return {}

    def spinning(self):
        return any(m.speed for m in self.motors.values()) or any(
            hasattr(d, "frequency") and d.value for d in self.pins.values())

    def do_servo(self, m):
        pin, angle = int(m["pin"]), float(m["angle"])
        if not 0 <= angle <= 180:
            raise ValueError("The angle must be between 0 and 180")
        with self.lock:
            if pin not in self.servos:
                self._pwmFree(pin)
                self.servos[pin] = self.component("servo").Servo(pin)
            servo = self.servos[pin]
        servo.setAngle(angle)  # sleeps 0.5 s, so it must not hold the lock
        return {"angle": angle}

    # --- kicker ---
    def do_arm(self, m):
        pin = int(m["pin"])
        with self.lock:
            if pin not in self.kickers:
                self._pwmFree(pin)
                self.kickers[pin] = {"kicker": self.component("kicker").Kicker(pin), "armed": 0}
            entry = self.kickers[pin]
            kicker = entry["kicker"]
            wait = max(0.0, kicker.CHARGING_TIME_SEC - (time.time() - kicker._lastInitializationTime))
            entry["armed"] = time.monotonic() + wait + ARM_WINDOW_SEC
        return {"wait": round(wait, 1)}

    def do_kick(self, m):
        entry = self.kickers.get(int(m["pin"]))
        if not entry or time.monotonic() > entry["armed"]:
            raise RuntimeError("Arm the kicker first")
        if not entry["kicker"].kick():
            raise RuntimeError("The kicker is still charging")
        entry["armed"] = 0
        return {}

    # --- sensors ---
    def do_sensor(self, m):
        kind, bus, address = m["kind"], int(m.get("bus", 1)), int(m["address"])
        key = (kind, bus, address)
        if key not in self.sensors:
            self.sensors[key] = getattr(self, "_open_" + kind)(bus, address)
        try:
            return {"values": self.sensors[key]()}
        except Exception:
            del self.sensors[key]  # reopen next time, the plug may have been out
            raise

    def _open_mpu6050(self, bus, address):
        from smbus2 import SMBus
        gyro = self.component("gyro").MPU6050(SMBus(bus), address)  # calibrates for about 2 s

        def read():
            accel, theta = gyro.get_accel(), dict(gyro.get_theta())
            return [["Angle X", round(theta["x"], 1), "°"], ["Angle Y", round(theta["y"], 1), "°"],
                    ["Angle Z", round(theta["z"], 1), "°"], ["Accel X", round(accel["x"], 2), "g"],
                    ["Accel Y", round(accel["y"], 2), "g"], ["Accel Z", round(accel["z"], 2), "g"],
                    ["Temperature", round(gyro.get_temp(), 1), "°C"]]
        return read

    def _open_hmc5883l(self, bus, address):
        from smbus2 import SMBus
        compass, i2c = self.component("compass"), SMBus(bus)
        compass.init(i2c)
        try:
            with open(compass.CAL_FILE) as f:
                calibration = json.load(f)
        except (OSError, ValueError):
            calibration = None

        def read():
            x, y = compass.read_xy(i2c)
            heading = compass.heading(x, y, calibration or {"x_off": 0, "y_off": 0, "x_rng": 1, "y_rng": 1})
            return [["Heading" if calibration else "Heading (not calibrated)", round(heading, 1), "°"],
                    ["Raw X", x, ""], ["Raw Y", y, ""]]
        return read

    def _open_vcnl4040(self, bus, address):
        sensor = self.component("vcnl").VCNL4040(bus, address)
        return lambda: [["Proximity", sensor.proximity, ""], ["Light", round(sensor.lux, 1), "lux"]]

    def _open_ads1x15(self, bus, address):
        from smbus2 import SMBus
        i2c = SMBus(bus)

        def channel(n):
            # single shot, AINn to ground, +-4.096 V, 128 samples/s (1600 on an ADS1015)
            # The dashboard's battery check may use the same chip. If it switched the input in
            # between, the settings read back differently, so try again.
            want = [0xC3 | (n << 4), 0x83]
            for _ in range(5):
                i2c.write_i2c_block_data(address, 0x01, want)
                time.sleep(0.009)
                if i2c.read_i2c_block_data(address, 0x01, 2) == want:
                    break
                time.sleep(0.005)
            else:
                raise RuntimeError("The analog converter is busy")
            high, low = i2c.read_i2c_block_data(address, 0x00, 2)
            raw = (high << 8) | low
            return (raw - 65536 if raw & 0x8000 else raw) * 4.096 / 32768
        return lambda: [[f"A{n}", round(channel(n), 3), "V"] for n in range(4)]

    # --- serial ---
    def do_serial_open(self, m):
        import serial
        self.do_serial_close()
        port = serial.Serial(m["port"], int(m.get("baud", 115200)), timeout=0.2)
        self.serial = port

        def pump():
            while self.serial is port:
                try:
                    data = port.read(max(1, min(4096, port.in_waiting)))
                except Exception as e:
                    if self.serial is port:
                        send(event="serial", error=str(e))
                    return
                if data:
                    send(event="serial", text=data.decode("utf-8", errors="replace"))
                    time.sleep(0.1)
        threading.Thread(target=pump, daemon=True).start()
        return {}

    def do_serial_write(self, m):
        if not self.serial:
            raise RuntimeError("Open a serial port first")
        self.serial.write(m["text"].encode("utf-8"))
        return {}

    def do_serial_close(self, m=None):
        port, self.serial = self.serial, None
        if port:
            port.close()
        return {}

    def do_ping(self, m):
        return {}

    # --- running ---
    def watchdog(self):
        while True:
            time.sleep(0.1)
            silent = time.monotonic() - self.lastMessage
            if silent > DEADMAN_SEC:
                with self.lock:
                    if self.spinning():
                        self.do_stop()
                        send(event="deadman")
            if silent > IDLE_SEC:
                self.shutdown()

    def shutdown(self):
        try:
            self.do_stop()
            with self.lock:
                for key in list(self.motors):
                    self._closeMotor(key)
                self._pwmFree(*list(self.pins), *list(self.servos), *list(self.kickers))
        finally:
            os._exit(0)

    def handle(self, m):
        try:
            result = getattr(self, "do_" + m["cmd"])(m)
            send(id=m.get("id"), ok=True, **result)
        except Exception as e:
            send(id=m.get("id"), ok=False, error=f"{type(e).__name__}: {e}")

    def run(self):
        threading.Thread(target=self.watchdog, daemon=True).start()
        slow = threading.Lock()

        def later(m):
            with slow:
                self.handle(m)
        send(event="ready")
        for line in sys.stdin:
            self.lastMessage = time.monotonic()
            m = json.loads(line)
            # Slow commands get their own thread, so "stop" and "ping" are always handled at once.
            if m["cmd"] in ("servo", "kick", "sensor"):
                threading.Thread(target=later, args=(m,), daemon=True).start()
            else:
                self.handle(m)
        self.shutdown()


if __name__ == "__main__":
    Agent(sys.argv[1], sys.argv[2]).run()
