"""Stand-in for pyserial, used by --fake only."""
import time


class SerialException(IOError):
    pass


class Serial:
    in_waiting = 1

    def __init__(self, port=None, baudrate=9600, timeout=None):
        self.closed, self.count = False, 0

    def _line(self):
        time.sleep(0.4)
        self.count += 1
        return f"12.{self.count % 10}#40.5#999#999#30.1#88.0\n".encode()

    def read(self, size=1):
        return self._line()

    def readline(self):
        return self._line()

    def write(self, data):
        return len(data)

    def reset_input_buffer(self):
        pass

    def close(self):
        self.closed = True
