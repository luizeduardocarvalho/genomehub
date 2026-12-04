# events - the local event log

A tiny append-only activity log (`events.jsonl`) on a participant's machine. The
one-shot CLI commands (`import`, `download`) append one JSON line each, and a
running node tails it into `/status` so the TUI can show the last import and
download even though they happened in separate processes.

It is best-effort observability and never load-bearing: every call swallows
errors, so a failed log write never fails the operation it records, and a
missing or unreadable log reads as "no history yet". `Tail` reads at most the
last 256 KiB of the file and discards the partial first line, keeping
`GET /status` constant-cost however large the log grows.
