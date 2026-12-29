# Superstrika Console

A web dashboard for the robot: hardware, programs, a console and settings. It only reads the code in `Superstrika/` and never changes it.

## Install

On your computer (needs Go):

```bash
make deploy PI=admin@superstrika.local
```

On the Pi:

```bash
cd ~/Superstrika-console && ./deploy/install.sh
```

The installer asks for a team password, installs the service and starts it. Then open `http://superstrika.local:8090`, and go through [PI_CHECKLIST.md](PI_CHECKLIST.md) once.

To update, run both commands again. To remove the service, run `./deploy/uninstall.sh`.

| Task | Command on the Pi |
|---|---|
| New password | `./bin/superstrika-console --set-password`, then restart |
| Restart | `sudo systemctl restart superstrika-console` |
| Messages | `journalctl -u superstrika-console -f` |

The dashboard uses plain HTTP, and its console can run any command on the Pi. Use it on your own network only, and never open its port to the internet.

## Why it is light

- One small Go program with no dependencies. Your browser does the drawing.
- Hardware tools are Python helpers that start when you use them and end when you leave the page.
- While a program runs, the dashboard only passes on its output (at most ten reads a second, four updates a second) and waits for the low-voltage alarm. Scans, pins, cameras and statistics are off.
- Programs run in their own cgroup, with 200 times the CPU weight of the dashboard.
- Without live preview, a program is started as plain Python. With live preview, `cv2.imshow` is redirected to the browser, and pictures are only encoded while someone watches.

## Capture

Takes photos from either camera for training the model. `Enter` captures, `1` to `9` choose a camera, `Backspace` deletes the last photo. Photos are saved in `data/captures/`, exactly as shown and without boxes.

**Download and delete** sends all photos as one zip. The Pi deletes them only after the browser has the whole file, and photos taken during the download stay. Until you leave the page, you can save the same zip again. The zip packs the photos without shrinking them, because JPEGs are compressed already.

## Safety

- **Stop all** kills the running program at once and switches off the motor, dribbler and kicker pins.
- Motors started on the Info page stop when the page is silent for one second.
- When a program ends, the motor, dribbler and kicker pins are switched off. You can turn this off in Settings.
- The dashboard cannot see programs started elsewhere, such as over SSH or in Docker. Do not use the hardware tools while one runs.

## Files

| Path | What it is |
|---|---|
| `main.go`, `internal/` | The server: `config`, `hw` (state, scans, alerts), `runner` (programs, shell, previews), `server` (web) |
| `helpers/` | Python parts: pins, cameras, launcher, flag reader. `fakes/` simulates hardware |
| `web/` | The pages. To add one, write a module with `open(root)` and list it in `pages` in `app.js` |
| `deploy/` | Service, installer, uninstaller |
| `data/` | Settings, password hash, alerts and custom main code. Created on first start, not in git |

`make fake` runs it on your computer with simulated hardware (set a password first with `./bin/superstrika-console --set-password`). `make test` runs the tests.
