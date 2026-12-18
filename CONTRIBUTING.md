# Contributing

Thanks for helping. Spawner is deliberately small: one Go binary, standard library only,
an embedded vanilla-JS UI with no build step. Please keep it that way.

## Setup

You need Go 1.27+ and Node 18+ (only for the JS unit tests). Workshop and LXD are needed
only to run against real workshops; the test suite uses in-process fakes.

```sh
make build       # go build -o workshop-spawner .
make test        # go test ./...
make race        # go test -race ./...
make vet
make js-test     # node --test tests/js/*.test.mjs
make demo        # demo server with seeded workshops on http://127.0.0.1:8490
make snap        # snapcraft pack (builds in an LXD container)
```

Run the daemon against your own workshops without a snap:

```sh
WS_USER=$USER ./workshop-spawner serve   # http://127.0.0.1:8484
```

All `WS_*` variables are listed in the README. `WS_LOG_LEVEL=debug` also logs the UI's
polling requests.

## Before you open a PR

- `go build ./... && go vet ./... && go test -race ./...` and `make js-test` pass (CI runs the same).
- Code is `gofmt`ed.
- Behavior changes come with tests. Bug fixes come with a test that fails without the fix.
- No new Go module dependencies, JS frameworks, build steps or external assets.
- Commits: short imperative subject, as in the existing history.

## Where things live

See [docs/architecture.md](docs/architecture.md) for the package map, [docs/api.md](docs/api.md)
for the HTTP API and [docs/security.md](docs/security.md) for the threat model.

- **workshopd protocol changes** belong in `internal/wsd` only. Extend the fake in
  `internal/wsdfake` alongside, including its failure knobs (`FailNextChange`,
  `HoldChanges`, `FailWaitNext`, `Delay`).
- **UI logic** that can be pure goes in `internal/server/static/lib.js` (it has a CommonJS
  tail so `node --test` can load it). `app.js` does rendering and wiring. Some JS tests run
  slices of `app.js` in a `vm` by function boundaries, so a function used from a new place
  may need adding to that test's harness.
- **Styling** follows [docs/design-refresh.md](docs/design-refresh.md): tokens in
  `app.css`'s `:root`, brand orange only on the mark and the one primary action per view,
  sentence case, nothing below 12px, both themes at WCAG AA.

## Rules that must not regress

- Every API-derived string in the UI goes through `esc()` (or `textContent`).
- Mutating endpoints keep the Host, Origin and CSRF checks; no tokens in query strings or
  logs.
- Writes as root into user directories go through `internal/fsafe`.
- Anything that runs in a project folder runs as the workshop user, with repository config
  hooks disabled.
- Settings are validated through `config.ValidateValue` everywhere they enter.
- Tests never touch the real desktop, workshopd or LXD (use the fakes and
  `Server.LaunchTerminal`).

## Screenshots

`docs/screenshots/` are rendered from the demo server. After visual changes:

```sh
make demo &   # wait for DEMO_URL, then capture at 1440px wide, 2x scale
google-chrome --headless=new --hide-scrollbars --window-size=1440,960 \
  --force-device-scale-factor=2 --blink-settings=preferredColorScheme=0 \
  --screenshot=docs/screenshots/inventory-dark.png http://127.0.0.1:8490/
touch /tmp/ws-demo.stop
```

Use `preferredColorScheme=1` for the light-theme shots.
