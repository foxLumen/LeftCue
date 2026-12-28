# Third-party notices

LeftCue’s own source is licensed under the [MIT License](LICENSE). The Web container includes the program and dependency notices under `/licenses`. Go and npm resolve dependency packages at build time from [go.mod](go.mod), [go.sum](go.sum), [web/package.json](web/package.json), and [web/package-lock.json](web/package-lock.json).

All direct and transitive dependencies in the current lockfiles use permissive open-source licenses (`MIT`, `Apache-2.0`, `BSD-2-Clause`, `BSD-3-Clause`, `ISC`, `0BSD`). Redistributing a compiled binary or bundled frontend assets requires preserving the applicable upstream license texts, copyright notices, and `NOTICE` files.

## Direct Go dependencies

| Module | License(s) |
| --- | --- |
| `github.com/creack/pty` | MIT |
| `github.com/klauspost/compress` | BSD-3-Clause, Apache-2.0, MIT |
| `github.com/pelletier/go-toml/v2` | MIT |
| `go.yaml.in/yaml/v3` | MIT, Apache-2.0 |
| `google.golang.org/protobuf` | BSD-3-Clause |
| `modernc.org/sqlite` | BSD-3-Clause |

Indirect Go modules (including `modernc.org/libc` with musl/Go notices and `modernc.org/memory`) are recorded in [go.mod](go.mod) and [go.sum](go.sum).

## Direct frontend dependencies

| Package | Role | License |
| --- | --- | --- |
| `vue` | Runtime UI | MIT |
| `echarts` | Runtime charts | Apache-2.0 |
| `@vitejs/plugin-vue` | Build | MIT |
| `vite` | Build | MIT |
| `typescript` | Build / Typecheck | Apache-2.0 |
| `vue-tsc` | Typecheck | MIT |
| `prettier` | Formatting | MIT |

Complete transitive frontend package versions and license identifiers are recorded in [web/package-lock.json](web/package-lock.json).

## Notable upstream notices

### Apache ECharts

```text
Apache ECharts
Copyright 2017-2026 The Apache Software Foundation

This product includes software developed at
The Apache Software Foundation (https://www.apache.org/).
```

When redistributing compiled binaries, also include the upstream license and notice files for `modernc.org/libc`, `modernc.org/memory`, `github.com/klauspost/compress`, and `go.yaml.in/yaml/v3`.

## Names and trademarks

Product, agent, model, and service provider names identify supported integrations and billing boundaries. Third-party names and trademarks belong to their respective owners and imply no affiliation or endorsement.
