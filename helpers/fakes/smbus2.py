"""Stand-in for smbus2, used by --fake only. Answers like the sensors on the robot."""
import math
import time


class SMBus:
    def __init__(self, bus=1):
        self.written = {}

    def __enter__(self):
        return self

    def __exit__(self, *a):
        pass

    def close(self):
        pass

    def read_byte_data(self, address, register):
        wave = int(200 * math.sin(time.time())) & 0xFFFF
        if address == 0x68:
            if register in (0x3F, 0x40):
                return 0x40 if register == 0x3F else 0
            return (wave >> 8) if register % 2 else wave & 0xFF
        return 0

    def write_byte_data(self, *a):
        pass

    def read_word_data(self, address, register):
        return {0x0C: 0x0186, 0x08: int(300 + 200 * math.sin(time.time())), 0x09: 420}.get(register, 0)

    def write_word_data(self, *a):
        pass

    def read_i2c_block_data(self, address, register, length):
        if (address, register) in self.written:
            return self.written[address, register]
        v = int(300 * math.sin(time.time())) & 0xFFFF
        return ([v >> 8, v & 0xFF] * 3)[:length]

    def write_i2c_block_data(self, address, register, data):
        self.written[address, register] = list(data)
