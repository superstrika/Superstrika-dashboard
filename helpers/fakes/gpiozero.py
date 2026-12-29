"""Stand-in for gpiozero, used by --fake only."""
import types


class GPIODeviceClosed(Exception):
    pass


exc = types.SimpleNamespace(GPIODeviceClosed=GPIODeviceClosed)


class _Device:
    def __init__(self, pin=None, *a, **k):
        self.pin, self.closed = pin, False

    def close(self):
        self.closed = True

    def _check(self):
        if self.closed:
            raise GPIODeviceClosed("closed")


class DigitalOutputDevice(_Device):
    def __init__(self, pin=None, active_high=True, initial_value=False, **k):
        super().__init__(pin)
        self._value = float(initial_value or 0)

    @property
    def value(self):
        return self._value

    @value.setter
    def value(self, value):
        self._check()
        if not 0 <= value <= 1:
            raise ValueError("value must be between 0 and 1")
        self._value = float(value)

    def on(self):
        self.value = 1

    def off(self):
        self.value = 0


class LED(DigitalOutputDevice):
    pass


class PWMOutputDevice(_Device):
    value, on, off = DigitalOutputDevice.value, DigitalOutputDevice.on, DigitalOutputDevice.off

    def __init__(self, pin=None, active_high=True, initial_value=0, frequency=100, **k):
        super().__init__(pin)
        self._value, self.frequency = float(initial_value), frequency


class PWMLED(PWMOutputDevice):
    pass


class DigitalInputDevice(_Device):
    value = 0


class Button(DigitalInputDevice):
    when_pressed = when_released = None


class AngularServo(_Device):
    angle = 0

    def detach(self):
        pass
