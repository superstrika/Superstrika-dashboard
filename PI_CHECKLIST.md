# Checklist for the Pi

These things could not be tested without the robot. **Lift the wheels off the ground and keep clear of the kicker.**

## Start

- [ ] `./deploy/install.sh` ends with an address, and the page opens there.
- [ ] `journalctl -u superstrika-console -n 20` shows no line that starts with `CPU priority:` or `voltage alarm:`.
- [ ] After `sudo reboot`, the dashboard comes back, without an "Unexpected reboot" pop-up.

## Info

- [ ] The device list matches what is connected. Compare I2C with `sudo i2cdetect -y 1`.
- [ ] The gyro shows live values, and Angle Z changes when you turn the robot.
- [ ] A free GPIO switches high and low (check with an LED or a multimeter).
- [ ] Each motor slider turns the wheel with that name. If not, fix the pins or direction in Settings.
- [ ] While a motor turns, switch off the Wi-Fi on your computer. The motor stops after about a second.
- [ ] **Stop all** stops a turning motor at once.
- [ ] The servo moves to the chosen angle. The kicker works only after Arm and the charging time.
- [ ] Pi camera: picture, focus, white balance, crop. USB camera: picture and its controls.
- [ ] Model test: the distance is about right with the ball at a measured distance.

## Power

- [ ] In Settings, set the three ADC inputs, calibrate them with a multimeter and save.
- [ ] The Info page shows the same battery voltage as the multimeter, also at a second, lower voltage.
- [ ] The current is about 0 at rest and rises when a motor turns. If it goes negative, change the sign of its factor.
- [ ] To test the alerts, set the limits in Settings just above the present voltage. Set them back afterwards.

## Capture

- [ ] `Enter` takes a photo with both cameras. The Pi camera also works at 2592 × 2592.
- [ ] **Download and delete** gives a zip that opens, and the count goes back to 0.

## Runner and Console

- [ ] Start `robot/tests/forward.py`, press Stop: the wheels stop and stay off.
- [ ] Start it again, press **Stop all**: the wheels stop at once.
- [ ] `hunterV2.py` with `--showLiveFeed` shows both cameras. It needs a `logs/` folder in the project.
- [ ] In the Console, `htop` works and resizes with the window.

## Alerts

- [ ] Low voltage: only if you have a safe way to cause it, such as an adjustable supply. Going below about 4.63 V shows the pop-up within a few seconds.
- [ ] Pull the power while the Pi is idle, then start it. The page says "The Pi rebooted because of …". Pulling the power can damage the SD card's files, so back up first.

## Speed

Run a program with a fixed workload and compare its detections per second:

- [ ] dashboard stopped (`sudo systemctl stop superstrika-console`, started over SSH)
- [ ] started from the Runner, page open
- [ ] started from the Runner with live preview

Meanwhile, look at the dashboard itself. The goal is under 20 MB (RSS, in kB) and under 1 % CPU without preview:

```bash
pidstat -r -u -p "$(pgrep -x superstrika-con)" 5 6
```

`pidstat` is in the package `sysstat`.
