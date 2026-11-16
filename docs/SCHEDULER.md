# Scheduled runs, tray, autostart, and the headless daemon

Audiliberate replaces `latest.sh`: incremental sync → license → download →
decrypt → tag/chapter → one `.m4b` per book. That pipeline can be driven three
ways, all sharing the same SQLite database and the same scheduling math:

| Driver | Best for | Entry point |
| --- | --- | --- |
| Desktop scheduler | a laptop/desktop that is sometimes open | Settings → Automatic runs |
| Tray | keep the app out of the way while it waits | tray icon menu |
| Headless daemon | a NAS/server, or a cron replacement | `audiliberate daemon` |

Nothing is encrypted at rest. The database at
`~/.config/audiliberate/audiliberate.db` is `0600` and holds auth tokens, the
device key, books, and the schedule clock. That is a deliberate decision, not
an oversight.

## Where the schedule lives

```json
{
  "schedule": {
    "enabled": true,
    "dailyAt": "03:30",
    "intervalHours": 0,
    "runOnLaunch": true,
    "catchUp": true
  },
  "closeToTray": true,
  "autostart": false
}
```

`~/.config/audiliberate/config.json` (mode `0600`).

- `enabled` — master switch.
- `dailyAt` — local wall-clock time `HH:MM`. Empty disables the daily slot.
- `intervalHours` — additionally run every N hours. `0` disables it.
- `runOnLaunch` — check for a missed slot when the app starts.
- `catchUp` — if a slot was missed while the app was closed, run shortly after
  startup instead of waiting for the next one.
- `closeToTray` — closing the window hides it and keeps the scheduler alive
  instead of quitting.
- `autostart` — remembers the last login-item choice. The authoritative state is
  whatever the OS has registered; the UI reads that on load.

Defaults on a fresh config: enabled, `03:30`, no interval, run-on-launch and
catch-up on, close-to-tray on, autostart off.

### Schedule clock in SQLite

Two `meta` keys make restarts and multiple frontends agree:

| Key | Value |
| --- | --- |
| `schedule_last_run` | RFC3339 time of the last **scheduled** run |
| `schedule_next_run` | RFC3339 time of the next planned run |

The slot is recorded *before* the run starts, so a crash, a `Stop`, or a
`SIGKILL` can never make the same slot fire twice. Manual runs (the Run all
button) do not touch these keys.

Because the keys live in the database, the desktop app and the daemon can be
pointed at the same file and will not duplicate work; the app also shows the
next run recorded by the last daemon run.

## Scheduling math (`internal/schedule`)

Pure functions, no I/O — `go test ./internal/schedule` covers them.

- Daily slots are rebuilt every day with `time.Date(..., time.Local)`, never by
  adding 24h, so daylight-saving transitions cannot drift the run time.
- Spring forward: if the wall time does not exist (02:30 in a zone that jumps
  02:00 → 03:00), the run lands at the first instant after the gap (03:00) —
  the same thing cron does. It is never scheduled an hour early or skipped for
  the day.
- Fall back: an ambiguous wall time resolves to its first occurrence.
- Interval slots are `last run + N hours` of absolute time, which is what
  "every 6 hours" means.
- Both may be configured; the earlier slot wins.
- Overdue interval slots collapse to "now" so a missed run happens immediately.

## Desktop behaviour

The scheduler lives in `desktop/scheduler.go`. On fire it:

1. emits `schedule:fired`,
2. runs `AppService.Sync(false)` (incremental library sync),
3. runs the pipeline with `all=true` (books already in the library are skipped),
4. emits `schedule:next` with the recomputed clock.

If a run is already in progress the slot is logged and skipped; the pipeline's
own guard prevents concurrent runs.

Events emitted for the UI: `schedule:next` (with
`{enabled,dailyAt,intervalHours,lastRun,nextRun,nextIn,note,running}`) and
`schedule:fired` (`{at}`).

### Tray

The tray icon is created at startup and stays after the window is hidden. Menu:

- status line — `Running…`, `Idle — next run in 3h 12m`, or `Idle — schedule off`
- Show Window
- Run now — incremental sync + all-books run
- Stop — cancels the run in progress
- Open Library — opens the configured library folder
- Quit Audiliberate — stops the scheduler and exits

A plain click on the icon restores the window. `--hidden` starts with the
window hidden, which is what the login item uses.

```bash
audiliberate-desktop --hidden   # start in the tray
```

A tray icon needs a StatusNotifier host (most Linux desktops and
Omarchy/Waybar provide one). Without one the app still runs; use the window.

### Autostart

Settings → Desktop → *Start Audiliberate at login (in the tray)* uses the Wails
autostart manager, which writes the platform-native registration:

- Linux: `~/.config/autostart/audiliberate.desktop`
- macOS: `SMAppService` (bundled) or `~/Library/LaunchAgents/*.plist`
- Windows: `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

The registration always passes `--hidden`. Toggling it takes effect at the next
login, not immediately. If the preference is on but the registration is missing
(binary moved), the app re-registers on the next start.

## Headless daemon

`audiliberate daemon` is the cron/`latest.sh` replacement. It opens the
database, runs once immediately, logs a summary, then sleeps until the next
slot until `SIGINT`/`SIGTERM`.

```bash
audiliberate daemon -db ~/.config/audiliberate/audiliberate.db \
    -schedule 03:30 -interval 0s -library ~/Audiobooks
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `-db` | `~/.config/audiliberate/audiliberate.db` | database path |
| `-schedule` | `03:30` | daily local `HH:MM`; empty disables the daily slot |
| `-interval` | `0s` | also run every N hours (`6h`, `24h`); `0` disables |
| `-once` | `false` | run one cycle and exit |
| `-library` | `~/Audiobooks` | output library |
| `-work` | `~/.cache/audiliberate/work` | staging folder |
| `-prefer` | `best` | `best`, `aaxc`, or `aax` |
| `-marketplace` | from config | `us`, `ca`, `uk`, `de`, … |
| `-no-sync` | `false` | skip the incremental library sync |

At least one of `-schedule` / `-interval` must be active. Exit status is `1`
when a `-once` cycle had failures, so a cron wrapper can alert.

Notes:

- Run it as the same user that owns the database; there is no privilege drop.
- Only one process should own the database file at a time on a NAS, because
  SQLite is a single-writer store. Point the daemon at the same DB the desktop
  app uses only when they are not running simultaneously.
- Cancelling (Ctrl-C, `systemctl stop`) aborts the run in progress and exits
  cleanly.

### systemd unit (user service)

`~/.config/systemd/user/audiliberate.service`:

```ini
[Unit]
Description=Audiliberate scheduled sync and download
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%h/.local/bin/audiliberate daemon \
    -db %h/.config/audiliberate/audiliberate.db \
    -schedule 03:30 \
    -library %h/Audiobooks
Restart=on-failure
RestartSec=5m
# The daemon writes to $HOME; keep it in the user session, not the system one.
WorkingDirectory=%h

[Install]
WantedBy=default.target
```

```bash
systemctl --user daemon-reload
systemctl --user enable --now audiliberate.service
loginctl enable-linger "$USER"   # keep it running without an active login
journalctl --user -u audiliberate -f
```

On a NAS without systemd (Synology, TrueNAS SCALE app jobs, plain cron), the
equivalent cron entry is:

```cron
30 3 * * * /volume1/@appstore/audiliberate/audiliberate daemon -once \
  -db /volume1/homes/me/.config/audiliberate/audiliberate.db \
  -library /volume1/homes/me/Audiobooks >> /volume1/homes/me/audiliberate.log 2>&1
```

`-once` runs a single cycle and exits, which is what cron wants; the systemd
unit keeps the process alive instead and lets it sleep between slots.

## Read-only status checks

```bash
# what the database thinks the clock is
sqlite3 ~/.config/audiliberate/audiliberate.db \
  "select key, value from meta where key like 'schedule_%'"

# what the library looks like
audiliberate list -limit 10
```
