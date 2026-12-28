# Third-party notices

unibridge is licensed under BSD-2-Clause (see `LICENSE`). It uses the third-party
software below. Each project keeps its own license and copyright. The full license
text of each Go module is in its source repository and in the module cache
(`go-licenses save ./...` collects them).

The Go list comes from `go-licenses report ./...` and covers every module linked into the binary
(direct and indirect). `unibridge-agent` links a part of these modules. The web list holds the production dependencies of `web/package.json`; their own
dependencies are installed by pnpm (see `web/pnpm-lock.yaml`) and are permissively licensed (MIT, ISC, Apache-2.0, BSD).
`mise run licenses` fails the build for a forbidden or restricted Go license.
`mise run lint` fails when a package or version in the two tables is not the one in use.

## Go modules (linked into the binary)

| Module | Version | License | Copyright |
| --- | --- | --- | --- |
| `connectrpc.com/connect` | v1.21.1 | Apache-2.0 | Copyright Buf Technologies, Inc |
| `github.com/davidlukac/escp-go` | v0.11.0 | MIT | Copyright (c) 2026 David Lukac |
| `github.com/dustin/go-humanize` | v1.1.0 | MIT | Copyright (c) 2005-2008  Dustin Sallings <dustin@spy.net> |
| `github.com/golang/snappy` | v1.0.0 | BSD-3-Clause | Copyright (c) 2011 The Snappy-Go Authors |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause | Copyright (c) 2009,2014 Google Inc |
| `github.com/mfridman/interpolate` | v0.2.0 | MIT | Copyright (c) 2014-2017 Buildkite Pty Ltd |
| `github.com/pressly/goose/v3` | v3.30.2 | MIT | Copyright (c) 2012 Liam Staskawicz, (c) 2016 Vojtech Vitek |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | Copyright (c) 2012 The Go Authors |
| `github.com/vishvananda/netlink` | v1.3.1 | Apache-2.0 | Copyright 2014 Vishvananda Ishaya, 2014 Docker, Inc |
| `github.com/vishvananda/netns` | v0.0.5 | Apache-2.0 | Copyright 2014 Vishvananda Ishaya, 2014 Docker, Inc |
| `go.uber.org/multierr` | v1.11.0 | MIT | Copyright (c) 2017-2021 Uber Technologies, Inc |
| `go.yaml.in/yaml/v3` | v3.0.6 | MIT and Apache-2.0 | Copyright (c) 2006-2011 Kirill Simonov, (c) 2011-2019 Canonical Ltd |
| `golang.org/x/crypto` | v0.62.0 | BSD-3-Clause | Copyright 2009 The Go Authors |
| `golang.org/x/sync` | v0.25.0 | BSD-3-Clause | Copyright 2009 The Go Authors |
| `golang.org/x/sys` | v0.51.0 | BSD-3-Clause | Copyright 2009 The Go Authors |
| `golang.org/x/term` | v0.49.0 | BSD-3-Clause | Copyright 2009 The Go Authors |
| `google.golang.org/protobuf` | v1.36.12 | BSD-3-Clause | Copyright (c) 2018 The Go Authors |
| `modernc.org/libc` | v1.80.2 | BSD-3-Clause | Copyright (c) 2017 The Libc Authors |
| `modernc.org/mathutil` | v1.7.1 | BSD-3-Clause | Copyright (c) 2014 The mathutil Authors |
| `modernc.org/memory` | v1.12.1 | BSD-3-Clause | Copyright (c) 2017 The Memory Authors |
| `modernc.org/sqlite` | v1.64.0 | BSD-3-Clause | Copyright (c) 2017 The Sqlite Authors |
| `oddparts.dev/unifi-emu` | v0.7.0 | MIT | Copyright (c) 2026 James Braid |

## Web UI production dependencies (bundled into the binary)

| Package | Version | License |
| --- | --- | --- |
| `@bufbuild/protobuf` | 2.17.0 | Apache-2.0 AND BSD-3-Clause |
| `@connectrpc/connect` | 2.4.2 | Apache-2.0 |
| `@connectrpc/connect-query` | 2.3.1 | Apache-2.0 |
| `@connectrpc/connect-web` | 2.4.2 | Apache-2.0 |
| `@tanstack/react-form` | 1.33.6 | MIT |
| `@tanstack/react-query` | 5.108.9 | MIT |
| `class-variance-authority` | 0.7.1 | Apache-2.0 |
| `clsx` | 2.1.1 | MIT |
| `date-fns` | 4.4.0 | MIT |
| `lucide-react` | 1.96.0 | ISC |
| `radix-ui` | 1.9.1 | MIT |
| `react` | 19.3.1 | MIT |
| `react-dom` | 19.3.1 | MIT |
| `react-router` | 8.5.5 | MIT |
| `shadcn` | 4.24.1 | MIT |
| `sonner` | 2.0.8 | MIT |
| `tailwind-merge` | 3.7.3 | MIT |
| `tw-animate-css` | 1.5.0 | MIT |
| `zustand` | 5.1.1 | MIT |

shadcn/ui components (copied into `web/src/components/ui`) are MIT licensed.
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
