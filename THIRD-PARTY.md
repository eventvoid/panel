# Third-party licenses

modularnost is Apache-2.0 (see [LICENSE](LICENSE)). This lists what it links
against and under which license.

Regenerate after changing dependencies:

```sh
scripts/licenses.sh
```

## Go modules compiled into the binary

32 modules: 19 Apache-2.0, 7 MIT, 6 BSD-3-Clause. No copyleft,
nothing that restricts redistributing the binary or the image.

| Module | Version | License |
| --- | --- | --- |
| github.com/Microsoft/go-winio | v0.6.2 | MIT |
| github.com/cespare/xxhash/v2 | v2.3.0 | MIT |
| github.com/containerd/errdefs | v1.0.0 | Apache-2.0 |
| github.com/containerd/errdefs/pkg | v0.3.0 | Apache-2.0 |
| github.com/danielgtaylor/huma/v2 | v2.39.1 | MIT |
| github.com/distribution/reference | v0.6.0 | Apache-2.0 |
| github.com/docker/go-connections | v0.8.2 | Apache-2.0 |
| github.com/docker/go-units | v0.5.0 | Apache-2.0 |
| github.com/dustin/go-humanize | v1.0.1 | MIT |
| github.com/felixge/httpsnoop | v1.1.0 | MIT |
| github.com/go-logr/logr | v1.4.4 | Apache-2.0 |
| github.com/go-logr/stdr | v1.2.2 | Apache-2.0 |
| github.com/mattn/go-isatty | v0.0.24 | MIT |
| github.com/moby/docker-image-spec | v1.3.1 | Apache-2.0 |
| github.com/moby/moby/api | v1.57.0 | Apache-2.0 |
| github.com/moby/moby/client | v0.6.3 | Apache-2.0 |
| github.com/ncruces/go-strftime | v1.0.0 | MIT |
| github.com/opencontainers/go-digest | v1.0.0 | Apache-2.0 |
| github.com/opencontainers/image-spec | v1.1.1 | Apache-2.0 |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause |
| go.opentelemetry.io/auto/sdk | v1.2.1 | Apache-2.0 |
| go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp | v0.70.0 | Apache-2.0 |
| go.opentelemetry.io/otel | v1.47.0 | Apache-2.0 |
| go.opentelemetry.io/otel/log | v1.47.0 | Apache-2.0 |
| go.opentelemetry.io/otel/metric | v1.47.0 | Apache-2.0 |
| go.opentelemetry.io/otel/trace | v1.47.0 | Apache-2.0 |
| go.yaml.in/yaml/v3 | v3.0.5 | Apache-2.0 (ships a NOTICE) |
| golang.org/x/sys | v0.47.0 | BSD-3-Clause |
| modernc.org/libc | v1.74.4 | BSD-3-Clause |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause |
| modernc.org/memory | v1.11.0 | BSD-3-Clause |
| modernc.org/sqlite | v1.57.0 | BSD-3-Clause |

Most of that list is pulled in by two direct dependencies: the Docker client SDK
and the pure-Go SQLite driver. The Go standard library covers the rest — HTTP,
templates, password hashing and crypto are all stdlib.

## Served to the browser

| | License |
| --- | --- |
| React, React DOM, React Router, TanStack Query, bundled into the SPA (`web/`) | MIT |
| `react-markdown` and `remark-gfm` (formatted release notes), bundled into the SPA | MIT |
| CodeMirror (`codemirror` and `@codemirror/*`) and its runtime dependencies (Lezer, `@marijn/find-cluster-break`, `crelt`, `style-mod`, `w3c-keyname`) | MIT |
| `yaml` (Compose YAML parsing) | ISC |
| `@cfworker/json-schema` (Compose schema validation) | MIT |
| Compose JSON schema from `compose-spec/compose-spec` at `6b3a2a93e77c30ded1aa8264307e74d1208a6eae` | Apache-2.0 |
| `@material/web` (the select, dialog, text field and switch) and `@material/material-color-utilities` (the palette from the seed color), bundled into the SPA | Apache-2.0 |
| The paths of the Material Symbols Outlined icons in `web/src/components/Icon.tsx`, from `@material-symbols/svg-400` 0.48.0 (the package itself is not a dependency) | Apache-2.0 |

## Inside the container image

The published image is not just the binary:

| | License |
| --- | --- |
| Alpine Linux base | BusyBox (GPL-2.0), musl (MIT), other packages (various) |
| `docker-cli`, installed for `docker stack deploy` | Apache-2.0 |
| `iptables`, `ip6tables` | GPL-2.0-or-later |

Each carries its own license texts inside the image, at
`/usr/share/licenses` and in the apk database. This file does not reproduce
them: redistributing the image redistributes those files along with it.

## The examples

`examples/hello-module` and `examples/metrics-module` are part of this
repository and covered by its license. They pull in nothing beyond the Go
standard library.
