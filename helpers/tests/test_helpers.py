"""python -m unittest discover helpers/tests   (ROBOT_DIR points at the Superstrika checkout)"""
import json
import os
import socket
import struct
import subprocess
import sys
import tempfile
import time
import unittest

HELPERS = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ROBOT = os.path.abspath(os.environ.get("ROBOT_DIR", os.path.join(HELPERS, "..", "..", "Superstrika")))
sys.path.insert(0, HELPERS)
import inspect_module
import launch

ENV = dict(os.environ, SSC_FAKE="1", PYTHONPATH=os.path.join(HELPERS, "fakes"), PYTHONDONTWRITEBYTECODE="1",
           PYTHONUNBUFFERED="1")


def helper(name, *arguments, **options):
    return [sys.executable, os.path.join(HELPERS, name), *arguments]


def frames(sock):
    """Yields (name, jpeg) from the preview socket."""
    f = sock.makefile("rb")
    while True:
        head = f.read(5)
        if len(head) < 5:
            return
        length, nameLength = struct.unpack(">IB", head)
        body = f.read(length - 1)
        yield body[:nameLength].decode(), body[nameLength:]


class Inspect(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        text = subprocess.run(helper("inspect_module.py", ROBOT, ROBOT + "/robot", ROBOT + "/main.py"),
                              capture_output=True, text=True, check=True, env=ENV).stdout
        cls.data = json.loads(text)
        cls.files = {f["path"]: f for f in cls.data["files"]}

    def test_every_file_is_listed_and_parsed(self):
        expected = {os.path.relpath(os.path.join(d, n), ROBOT) for d, _, names in os.walk(ROBOT + "/robot")
                    for n in names if n.endswith(".py")} | {"main.py"}
        self.assertEqual(set(self.files), expected)
        self.assertEqual([f["path"] for f in self.files.values() if f["error"]], [])

    def test_flags_match_the_source(self):
        for path, info in self.files.items():
            with open(os.path.join(ROBOT, path), encoding="utf-8") as f:
                count = f.read().count(".add_argument(")
            self.assertEqual(len([f for f in info["flags"] if not f.get("shared")]), count, path)

    def test_how_files_run(self):
        self.assertEqual(self.files["robot/hunterV2.py"]["how"], "module")
        self.assertEqual(self.files["robot/hunterV2.py"]["target"], "robot.hunterV2")
        self.assertEqual(self.files["robot/PIDAnalysis/runLog.py"]["how"], "module")
        self.assertEqual(self.files["robot/calibration/focus_tuner.py"]["how"], "path")
        self.assertEqual(self.files["robot/components/compass.py"]["how"], "path")
        self.assertFalse(self.files["robot/keeper.py"]["hasMain"])

    def test_flag_details(self):
        flags = {f["flag"]: f for f in self.files["robot/hunterV2.py"]["flags"]}
        self.assertEqual(flags["--showLiveFeed"]["action"], "store_true")
        self.assertEqual(flags["--modelVersion"]["default"], 4.5)
        self.assertEqual(flags["--scalerCrop"]["nargs"], 4)
        own = {f["flag"]: f for f in self.files["robot/components/raspiCamera.py"]["flags"]}
        self.assertFalse(own["--camera"]["rejected"])  # accepted as a prefix of --cameraIndex

    def test_constants(self):
        self.assertEqual(len(self.data["constants"]["MOTOR_PINS"]), 8)
        self.assertEqual(self.data["constants"]["LOG_PATH"], "./logs/main.log")


class Launch(unittest.TestCase):
    def test_replace_main(self):
        source = 'x = 1\nif __name__ == "__main__":\n    print(x)\ny = 2\n'
        self.assertEqual(launch.replaceMain(source, 'if 1:\n    print("new")'),
                         'x = 1\nif 1:\n    print("new")\ny = 2\n')
        self.assertIn("print(2)", launch.replaceMain("x = 1\n", "print(2)"))

    def test_replace_main_in_every_robot_file(self):
        for folder, _, names in os.walk(ROBOT + "/robot"):
            for name in names:
                if name.endswith(".py"):
                    with open(os.path.join(folder, name), encoding="utf-8") as f:
                        result = launch.replaceMain(f.read(), "print('custom')")
                    compile(result, name, "exec")
                    self.assertNotIn('"__main__"', result, name)

    def run_launch(self, *arguments):
        return subprocess.run(helper("launch.py", *arguments), capture_output=True, text=True, cwd=ROBOT, env=ENV)

    def test_custom_main_in_module(self):
        with tempfile.NamedTemporaryFile("w", suffix=".py") as f:
            f.write("m = motor7046(1, 2)\nm.speed = 50\nprint(m.speed, __name__, __package__)\n")
            f.flush()
            result = self.run_launch("module", "robot.components.motor", "--main", f.name, "--")
        self.assertEqual(result.stdout.strip(), "0.5 __main__ robot.components", result.stderr)

    def test_flags_reach_the_program(self):
        with tempfile.NamedTemporaryFile("w", suffix=".py") as f:
            f.write("print(args.debug, args.i2c)\n")
            f.flush()
            result = self.run_launch("module", "robot.components.dribbler", "--main", f.name, "--", "--debug")
            self.assertIn("NameError", result.stderr)  # dribbler has no args of its own
        result = self.run_launch("module", "robot.components.dribbler", "--", "--nonsense")
        self.assertIn("unrecognized arguments", result.stderr)


class Preview(unittest.TestCase):
    def test_imshow_is_redirected_and_keys_arrive(self):
        ours, theirs = socket.socketpair()
        script = ("import cv2, numpy as np, time\n"
                  "end = time.time() + 8\n"
                  "while time.time() < end:\n"
                  "    cv2.imshow('Window', np.zeros((64, 64, 3), np.uint8))\n"
                  "    if cv2.waitKey(1) & 0xFF == ord('q'):\n"
                  "        print('got q'); break\n")
        with tempfile.NamedTemporaryFile("w", suffix=".py") as f:
            f.write(script)
            f.flush()
            process = subprocess.Popen(helper("launch.py", "path", f.name, "--"), stdout=subprocess.PIPE, text=True,
                                       pass_fds=[theirs.fileno()], env=dict(ENV, SSC_PREVIEW_FD=str(theirs.fileno())))
            theirs.close()
            ours.settimeout(20)
            stream = frames(ours)
            name, jpeg = next(stream)
            self.assertEqual((name, jpeg[:2]), ("Window", b"\xff\xd8"))
            ours.sendall(b"w1\n")
            start = time.time()
            for _ in range(5):
                next(stream)
            self.assertGreater(time.time() - start, 0.7)  # limited to 5 fps
            ours.sendall(b"k113\n")
            self.assertEqual(process.communicate(timeout=20)[0].strip(), "got q")


class Gpio(unittest.TestCase):
    def setUp(self):
        self.p = subprocess.Popen(helper("gpio_agent.py", ROBOT, "robot"), stdin=subprocess.PIPE,
                                  stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, env=ENV)
        self.assertEqual(self.read()["event"], "ready")

    def tearDown(self):
        self.p.stdin.close()
        self.p.wait(5)
        self.p.stdout.close()

    def read(self):
        return json.loads(self.p.stdout.readline())

    def ask(self, **m):
        self.p.stdin.write(json.dumps(dict(m, id=1)) + "\n")
        self.p.stdin.flush()
        return self.read()

    def test_pins(self):
        self.assertEqual(self.ask(cmd="pin", pin=4, mode="out", value=1)["value"], 1)
        self.assertEqual(self.ask(cmd="pin", pin=4, mode="out", value=0)["value"], 0)
        self.assertEqual(self.ask(cmd="pin", pin=4, mode="pwm", value=30)["value"], 0.3)
        self.assertTrue(self.ask(cmd="pin", pin=4, mode="release")["ok"])

    def test_motor_stops_without_messages(self):
        self.assertEqual(self.ask(cmd="motor", pins=[21, 22], speed=40)["speed"], 40)
        start = time.time()
        self.assertEqual(self.read()["event"], "deadman")
        self.assertLess(time.time() - start, 1.6)

    def test_kicker_needs_arming_and_charging(self):
        self.assertIn("Arm", self.ask(cmd="kick", pin=25)["error"])
        self.assertGreater(self.ask(cmd="arm", pin=25)["wait"], 19)
        self.assertIn("charging", self.ask(cmd="kick", pin=25)["error"])

    def test_sensors_and_servo(self):
        self.assertEqual(self.ask(cmd="sensor", kind="vcnl4040", address=0x60)["values"][0][0], "Proximity")
        self.assertEqual(len(self.ask(cmd="sensor", kind="ads1x15", address=0x48)["values"]), 4)
        self.assertEqual(self.ask(cmd="sensor", kind="hmc5883l", address=0x1E)["values"][1][0], "Raw X")
        self.assertEqual(self.ask(cmd="servo", pin=6, angle=35)["angle"], 35)
        self.assertIn("between", self.ask(cmd="servo", pin=6, angle=200)["error"])
        self.assertTrue(any(v[0] == "Angle Z" for v in self.ask(cmd="sensor", kind="mpu6050", address=0x68)["values"]))


class Camera(unittest.TestCase):
    def start(self, **options):
        ours, theirs = socket.socketpair()
        ours.settimeout(60)
        ours.sendall(b"w1\n")
        p = subprocess.Popen(
            helper("camera_agent.py", json.dumps(dict(project=ROBOT, package="robot", index=0, **options))),
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
            pass_fds=[theirs.fileno()], env=dict(ENV, SSC_PREVIEW_FD=str(theirs.fileno())))
        theirs.close()
        self.addCleanup(lambda: (p.kill(), p.wait(), p.stdin.close(), p.stdout.close(), p.stderr.close(), ours.close()))
        return p, frames(ours)

    def read(self, p, want):
        while True:
            line = p.stdout.readline()
            self.assertTrue(line, "agent ended: " + (p.stderr.read()[-1500:] if not line else ""))
            m = json.loads(line)
            self.assertNotEqual(m.get("event"), "failed", m)
            if m.get("event") == want or (want == "reply" and "ok" in m):
                return m

    def command(self, p, **m):
        p.stdin.write(json.dumps(dict(m, id=1)) + "\n")
        p.stdin.flush()
        return self.read(p, "reply")

    def test_pi_live(self):
        p, stream = self.start(mode="live", kind="pi")
        names = {c["name"] for c in self.read(p, "opened")["controls"]}
        self.assertLessEqual({"LensPosition", "AwbEnable", "RedGain", "Brightness"}, names)
        self.assertEqual(next(stream)[1][:2], b"\xff\xd8")
        # Crops outside the sensor are pushed back inside, and tiny ones are enlarged.
        self.assertEqual(self.command(p, cmd="crop", crop=[4500, 2500, 100])["crop"], [4308, 2292, 300])
        self.assertTrue(self.command(p, cmd="set", name="AwbEnable", value=False)["ok"])
        self.assertFalse(self.command(p, cmd="set", name="Nope", value=1)["ok"])

    def photo(self, **options):
        import cv2
        with tempfile.TemporaryDirectory() as folder:
            target = os.path.join(folder, "captures")
            p, stream = self.start(mode="live", captureDir=target, **options)
            self.read(p, "opened")
            first, second = (self.command(p, cmd="capture")["photo"] for _ in range(2))
            self.assertNotEqual(first["name"], second["name"])
            self.assertEqual(sorted(os.listdir(target)), sorted([first["name"], second["name"]]))
            self.assertEqual(os.path.getsize(os.path.join(target, first["name"])), first["bytes"])
            self.assertEqual(cv2.imread(os.path.join(target, first["name"])).shape[:2], (first["height"], first["width"]))
            return first["width"], first["height"]

    def test_photo_pi_full_size(self):
        self.assertEqual(self.photo(kind="pi", size=2592), (2592, 2592))

    def test_photo_pi_small_crop_is_not_enlarged(self):
        self.assertEqual(self.photo(kind="pi", size=2592, crop=[1000, 800, 900]), (900, 900))

    def test_photo_usb(self):
        self.assertEqual(self.photo(kind="usb"), (480, 480))

    def test_usb_live(self):
        p, stream = self.start(mode="live", kind="usb")
        names = {c["name"] for c in self.read(p, "opened")["controls"]}
        self.assertIn("white_balance_temperature", names)
        self.assertEqual(self.command(p, cmd="crop", crop=None)["crop"], [80, 0, 480])
        next(stream)

    def test_usb_locked_controls(self):
        """The simulated camera refuses a locked value, as real ones do."""
        p, _ = self.start(mode="live", kind="usb")
        controls = {c["name"]: c for c in self.read(p, "opened")["controls"]}
        for locked, automatic, value in (("white_balance_temperature", "white_balance_automatic", 3000),
                                         ("exposure_time_absolute", "auto_exposure", 400)):
            self.assertEqual(controls[locked]["needsOff"], automatic)
            self.assertIs(controls[automatic]["value"], True)
            for name, new in ((locked, value), (automatic, False), (locked, value + 1), (automatic, True), (locked, value)):
                reply = self.command(p, cmd="set", name=name, value=new)
                self.assertTrue(reply["ok"], (name, new, reply))

    def model(self, **options):
        try:
            import ultralytics, onnxruntime  # noqa
        except ImportError:
            self.skipTest("ultralytics is not installed")
        if sys.version_info < (3, 10):
            self.skipTest("the robot code needs Python 3.10")
        p, stream = self.start(mode="test", model=ROBOT + "/robot/models/best-V8.0.onnx", **options)
        self.read(p, "opened")
        result = self.read(p, "objects")
        self.assertEqual(set(result["objects"]), {"Ball", "BlueGoal", "YellowGoal"})
        self.assertEqual(next(stream)[1][:2], b"\xff\xd8")
        print(options["kind"], result)

    def test_model_on_webcam(self):
        self.model(kind="usb", focalLength=199.45, servoAngle=35)

    def test_model_on_pi_camera(self):
        self.model(kind="pi", topCamera=True)


if __name__ == "__main__":
    unittest.main()
