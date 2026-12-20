# Third-party notices

unibridge is licensed under BSD-2-Clause (see `LICENSE`). It uses the third-party
software below. Each project keeps its own license and copyright. The full license
text of each Go module is in its source repository and in the module cache
(`go-licenses save ./...` collects them).

This list holds direct dependencies only. Versions are in `go.mod` and `web/pnpm-lock.yaml`.

## Go modules (linked into the binary)

| Module | Version | License | Copyright |
| --- | --- | --- | --- |
| `oddparts.dev/unifi-emu` | v0.7.0 | MIT | Copyright (c) 2026 James Braid |
| `github.com/davidlukac/escp-go` | v0.11.0 | MIT | Copyright (c) 2026 David Lukac |
| `connectrpc.com/connect` | v1.21.1 | Apache-2.0 | Copyright Buf Technologies, Inc. |
| `google.golang.org/protobuf` | v1.36.12 | BSD-3-Clause | Copyright (c) 2018 The Go Authors |
| `modernc.org/sqlite` | v1.64.0 | BSD-3-Clause | Copyright (c) 2017 The Sqlite Authors |
| `github.com/pressly/goose/v3` | v3.30.2 | MIT | Copyright (c) 2012 Liam Staskawicz, (c) 2016 Vojtech Vitek |
| `go.yaml.in/yaml/v3` | v3.0.6 | MIT and Apache-2.0 | Copyright (c) 2006-2011 Kirill Simonov, (c) 2011-2019 Canonical Ltd |
| `golang.org/x/crypto` | v0.62.0 | BSD-3-Clause | Copyright 2009 The Go Authors |
| `golang.org/x/term` | v0.49.0 | BSD-3-Clause | Copyright 2009 The Go Authors |

## Web UI (bundled into the binary)

| Package | License |
| --- | --- |
| `react`, `react-dom` | MIT |
| `react-router` | MIT |
| `zustand` | MIT |
| `@tanstack/react-form`, `@tanstack/react-query` | MIT |
| `@connectrpc/connect`, `@connectrpc/connect-web`, `@connectrpc/connect-query` | Apache-2.0 |
| `@bufbuild/protobuf` | Apache-2.0 AND BSD-3-Clause |
| `date-fns` | MIT |
| `radix-ui` | MIT |
| `lucide-react` | ISC |
| `class-variance-authority` | Apache-2.0 |
| `clsx`, `tailwind-merge`, `sonner`, `tw-animate-css` | MIT |
| shadcn/ui components (copied into `web/src/components/ui`) | MIT |

Development-only tools (Vite, Vitest, TypeScript, ESLint, Prettier, Playwright, Tailwind CSS, Testing Library)
are not part of the shipped binary.

## Code copied from other projects

- `testdata/systemcfg/*.txt`: sample `system_cfg` pushes adapted from the captures in
  `disunified` (`docs/fixtures/controller-10.6.*`). Secrets are redacted. MIT, Copyright (c) 2026 Clint Goudie-Nice (TechBlueprints).
- `internal/class`: the key semantics (VLAN matrix, Allow All, mirror and aggregate keys, `speed_caps` bits, port_table fields)
  were learned from `disunified` (`internal/unificfg`, `internal/device`) and `unifi-emu`. The code is new, not copied.

Other entries:

None yet. Code adapted from MIT projects (for example `disunified`) keeps its original
copyright header in the copied file and gets an entry here.

## Not affiliated

unibridge is not affiliated with, endorsed by or sponsored by Ubiquiti Inc. or TP-Link.
"UniFi" and "Ubiquiti" are trademarks of Ubiquiti Inc. "TP-Link" is a trademark of TP-Link Corporation Limited.
