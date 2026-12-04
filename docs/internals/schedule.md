# schedule - off-hours activity windows

Package `internal/schedule` parses and evaluates recurring local-time activity
windows so nodes, seeders and compute workers can run during off-hours. The
user-facing flag is described in the [seeding guide](../guides/seeding.md).

## Grammar

Specifications are case-insensitive:

- `""` or `always`: active at all times. The zero `Window` is also always active.
- `HH:MM-HH:MM`: active every day in that local-time window.
- `<days> HH:MM-HH:MM`, where `<days>` is `daily`, `everyday`, `*`, `weekdays`,
  `weekends`, or a comma-separated list of weekday names or abbreviations
  (for example `mon,wed,fri`).

Windows are evaluated in the timestamp's own time zone.

## Overnight windows

When the end is at or before the start (for example `22:00-06:00`) the window
wraps into the next morning and belongs to the day it started. For
`weekdays 22:00-06:00`, Friday's window runs from Friday 22:00 to Saturday
06:00, and Monday 02:00 is inactive because Sunday night is not a weekday.

## Next change

`NextChange` returns how long until the active state flips, or 0 if it never
does. Every transition happens at the start time, the end time or midnight on
one of the next eight local calendar days, so only those candidates are checked.

## HTTP gate

`Gate` wraps a handler so data routes answer 503 with `Retry-After` outside the
window, while `/healthz`, `/status`, `/metrics` and `/events` stay reachable for
health checks and observability.
