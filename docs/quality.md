# Code quality

How we know the Go backend is in good shape, what CI enforces on every pull
request, and where the known weak spots are. The numbers below are the
baseline measured on 2026-12-09 against `main` (after #43); update them when
a ratchet moves.

## What CI enforces

CI runs these jobs (`.github/workflows/ci.yml` and the workflows named
below). A pull request runs only the quick ones, each when it touches what it
checks; the rest run on `main` after the merge (see "Which checks run when"
below). The single **CI result** check sums the run up: it fails when any job
failed or was cancelled, and counts a skipped job as a pass.

| Check | Command | What it guards |
|---|---|---|
| go vet, gofmt | `go vet ./...` | Suspicious constructs, formatting |
| Tests | `make test` | Contract tests (one or more per route) and the behaviour tests, on Postgres (`VAULTDRIVE_TEST_POSTGRES`; `make test-db` starts one) |
| Route coverage | `make coverage` | The README coverage tables match the tests |
| Lint | `make lint` | `golangci-lint` with `.golangci.yml`; zero findings allowed |
| Race detector | `make race-pr` | Data races in every package, and in the server's concurrency tests |
| Statement coverage | `make cover` | Total Go statement coverage may not fall below the floor (`COVER_MIN`, now **78%**) |
| Fuzz seeds | part of `make test` | Every fuzz target's seed corpus runs as an ordinary test |
| Docker | image build, Caddyfile, start and ping | The shipped image works |
| Browser tests | `e2e/scripts/ci-run.sh` (`.github/workflows/e2e.yml`) | Proton's real web apps against a fresh server per spec, through Playwright ([e2e/README.md](../e2e/README.md#ci)) |
| S3 backends | `make test-backends`, three block stores | The server works with every block store |
| Load test, small | `tools/loadtest -clients 20 -duration 20s` (`.github/workflows/load.yml`) | No failed request, no p99 over 1 s, on Postgres |

### Which checks run when

A pull request gets a quick check only, so it is green in minutes and can be
merged at once: everything slow runs on `main` after the merge, and a failure
there is fixed on `main` (the "main is red" issue below). `.github/ci/changes.sh`
decides which of the quick jobs a PR needs, from its diff; try it with
`.github/ci/changes.sh path/one path/two`. Pushes to `main` and release
branches, the nightly schedule and a manual run (`workflow_dispatch`, also on
a branch, to run the full suite before merging) run everything.

| Job | On a pull request |
|---|---|
| `make test` (with vet and gofmt), `make coverage` | Go code changed (see the next line). A web-only change (`web/`, `sdk/`, `e2e/packages/`) skips them: its quick check is the Node tests, a few seconds |
| How CI runs them | `make test` runs every package but `./internal/server`; the server suite (about 20 minutes on Postgres in one job) runs in four "server tests" shards side by side (`.github/ci/backend-shard.sh`), each recording its routes, and `make coverage` adds the four route lists up instead of running the suite again |
| Docker image | Go code, `web/Caddyfile` or the Dockerfile changed |
| Lint, govulncheck | Go code changed (`*.go`, `go.mod`, `internal/`, `cmd/`, `tools/`, `Makefile`, or any path no rule names) |
| Monitoring config | `deploy/monitoring` |
| Node tests | `web/`, `sdk/`, `e2e/packages/` |
| npm audits | Their lockfiles, or the web client pins |
| Pinned actions | Always |
| Race detector, statement coverage, one database connection, Postgres and S3 backends, upgrade from the previous release, against a real Keycloak, source tree and server image scans | Never: `main`, nightly and manual runs only |
| Browser tests (`e2e.yml`), load test (`load.yml`), web apps image (`web.yml`) | Never. They run on `main` every three hours when `main` changed since their last finished run (each workflow's `fresh` job), and on demand. Then the browser tests run every shard |

Main and the nightly run every shard and every backend. The whole server
suite on Postgres takes about 25 minutes in one job, so on `main` each block
store variant runs it in three shards side by side (`.github/ci/backend-shard.sh`). When one of those
runs fails, `.github/workflows/main-red.yml` opens an issue titled "main is
red" (or comments on the open one): fix main before merging more, then close
it. On a pull request, a change to `.github/workflows/` or `.github/ci/` turns on every quick job. A new
commit cancels a pull request's older CI and browser test runs. A `main` run is
never cancelled: while one runs, only the newest waiting run is kept, so the
newest merge is checked in full even when merges land faster than a run takes,
and main holds at most one running and one waiting run per workflow. Release
branches, manual runs and the nightly have their own groups. Markdown files change
no test, wherever they are.

A nightly workflow (`.github/workflows/quality-nightly.yml`, also runnable by
hand) runs the slow checks: the race detector over the whole server test
suite (about 20 minutes, because SRP's bcrypt is slow under `-race`) and
every fuzz target for a few minutes each. A crashing input is uploaded as a
workflow artifact; commit it under `testdata/fuzz/` with the fix so it stays
a regression test.

The full load test (50 clients for 60 s, on Postgres) runs on every
push to main and nightly; its reports are kept as the `loadtest-*` artifacts
(docs/performance.md, "In CI").

### Lenient now, tighter over time

The gate started with only the linters that were clean, or nearly clean, on
the baseline, so that no thread is blocked by issues it did not cause. The
complexity linters are ceilings set just above the worst function today
(`gocyclo` 50, `gocognit` 115): they stop things getting worse without
asking anyone to refactor first. To tighten, fix one linter's findings from
the table below, move it into `enable` in `.golangci.yml`, and update this
page. Raise `COVER_MIN` in the `Makefile` whenever total coverage rises.

## Baseline

### Static analysis

`go vet`: clean. `staticcheck` (2026.2.2): 3 findings, all fixed in the PR
that added this page (deprecated `ecdsa.PublicKey.X/Y` and
`elliptic.IsOnCurve` in FIDO2 key parsing, replaced with
`ecdsa.ParseUncompressedPublicKey`; one type switch).

`golangci-lint` v2.16.0, all of the following measured over non-test and
test code. *Enforced* linters are at zero.

| Linter | Findings | Status | Notes |
|---|---:|---|---|
| govet, staticcheck, ineffassign, unused, bodyclose, nilerr, unconvert, misspell, copyloopvar, durationcheck, predeclared, wastedassign | 0 | **enforced** | Two deliberate `nilerr` cases are marked with a reason |
| rowserrcheck | 0 (was 17) | **enforced** | Every `rows` loop now checks `rows.Err()`, so a failure mid-scan is an error instead of a silently short list |
| errorlint | 0 (was 18) | **enforced** | Sentinel comparisons use `errors.Is`/`errors.As`. `errorf` is off: wrapping only our sentinel and printing the library error with `%v` is deliberate |
| gocyclo (ceiling 50), gocognit (ceiling 115) | 0 over ceiling | **enforced** | See hotspots below |
| sqlclosecheck | 132 on main 66f26d6 | **enforced per area** | On in `internal/store` files as SQL moves there (`.golangci.yml`); the rest closes `rows` by hand, which leaks only on a panic |
| errcheck | 148 non-test on main 66f26d6, 51 unchecked `Row.Scan` | **enforced per area** | On in `internal/store` files as SQL moves there |
| noctx | 817 non-test on main 66f26d6 | **enforced per area** | On in `internal/store` files as SQL moves there. Reads take the request context; writes run without its cancellation (`context.WithoutCancel`) so a disconnect never cuts one off |
| gosec | 53 (35 non-test) | review | Mostly integer conversions in the protobuf code (bounded by the wire format) and table names joined into SQL from constant lists. Cookies without `Secure` are deliberate for plain-HTTP local setups |
| goconst, perfsprint, prealloc, unparam, usestdlibvars | ~880 | not planned | Style; mostly repeated route strings in tests |

### Tests and coverage

* 6 test packages, all passing; the server suite takes about 90 s.
* **Race detector: no races** over the full suite (`go test -race ./...`,
  the server package alone 18.5 min).
* Statement coverage with `-coverpkg` (a package's coverage counts the tests
  of every package that exercises it):

| Package | Statements | Covered |
|---|---:|---:|
| cmd/vaultdrive | 257 | 39.3% |
| internal/account | 78 | 69.2% |
| internal/cryptocompat | 299 | 82.6% |
| internal/rts | 460 | 84.1% |
| internal/server | 8067 | 80.4% |
| internal/srpmod | 14 | 71.4% |
| internal/store | 34 | 73.5% |
| **total** | 9209 | **79.3%** |

Route coverage (every route has a contract test) is tracked separately in the
README's coverage table.

### Fuzzing

16 fuzz targets cover the code that reads untrusted bytes:

| Target | Package | Input |
|---|---|---|
| FuzzJSONRoutes | server | Arbitrary JSON bodies and path IDs against 32 routes, signed in |
| FuzzAuth | server | SRP login with arbitrary usernames, sessions, ephemerals and proofs |
| FuzzBlockUpload | server | Arbitrary multipart bodies and boundaries to a block upload URL |
| FuzzSmallUpload | server | Arbitrary multipart bodies to the small-file upload |
| FuzzCheckLengths | server | Request bodies against the field length limits |
| FuzzParseAuthData, FuzzParseCOSEKey | server | WebAuthn authenticator data and CBOR keys |
| FuzzOriginAllowed | server | WebAuthn origin check: an allowed origin must be the RP or a subdomain |
| FuzzStorageToken | server | Block URL tokens: only the token minted for that block and operation passes |
| FuzzUnmarshalClientMessage, FuzzUnmarshalServerMessage, FuzzUnmarshalCommit, FuzzUnmarshalEvent, FuzzVerifyToken | rts | The Docs relay's protobuf frames and connection tokens |
| FuzzOccurrences, FuzzParseTrigger | calrecur | Calendar repeat rules (RRULE) and alarm trigger durations |

The HTTP targets assert that no input gets a 5xx answer. They found two bugs,
both fixed with the targets:

* A request body cut short (or over the size limit) while a block was being
  stored was answered `500 Internal error`; it is now `422` (or `413`).
* `checkLengths` stopped walking a body nested more than 32 levels deep and
  let it through unchecked, so nesting could carry a string past the field
  limits. A body nested that deeply is now refused.

Run one target locally with
`go test ./internal/server -run '^$' -fuzz '^FuzzJSONRoutes$' -fuzztime 60s`,
or all of them with `make fuzz FUZZTIME=30s`. A new target also needs a line in
the nightly workflow's matrix.

### Complexity and size

* 18.6k lines of non-test Go, 14.4k lines of tests.
* Average cyclomatic complexity 5.9. 46 functions above 15, 4 above 30.
* Hotspots (cyclomatic): `copyLink` 49, `submitExtractedData` 34,
  `extractionQueue` 32, `smallUpload` 31, `listAlbumChildren` 30,
  `createDevice` 30, `moveLink` 29, `requestBlockUpload` 28.
* 13 non-test functions are longer than 80 lines; the longest is `copyLink`
  (193 lines).
* Largest files: `photos.go` 1821 lines, `drive.go` 1558, `misc.go` 1052,
  `files.go` 997.
* Duplication (`dupl`, 100 tokens): one pair, in `sharing.go`.

## Architecture review

An independent read of the backend's structure, with what was done about each
point and what is left.

**Layering.** `internal/store` holds only the schema, `Open`, `Tx` and ID
helpers; all ~580 SQL statements live inline in the HTTP handlers of the one
`internal/server` package (19k lines). That has kept the many parallel threads
fast, and the contract tests pin the behaviour, but it means there is no seam
to unit-test data access, and the same queries (link lookup, permission
checks, quota) are repeated in several handlers. Recommendation: when the
web client works end to end, extract a data-access layer area by area
(links, revisions and blocks first), behind the existing tests. Not started,
to avoid conflicting with active threads.

**Error handling.** Consistent and good: handlers return `*apiError` values
built by `errf`, and `writeErr` turns anything else into a logged
`500 Internal error` without leaking details. Sentinel comparisons now go through `errors.Is` and every row loop checks
`rows.Err()` (both linters enforced). Left: best-effort `Row.Scan` calls whose
errors are dropped (errcheck).

**Transactions.** Postgres at READ COMMITTED, with per-resource advisory locks
(docs/storage.md, "Transactions"), `Store.Tx` used about 80 times. Some checks happen
before the transaction that acts on them (for example the quota check in the
small-file upload), so two concurrent uploads can both pass it; the overshoot
is bounded by one request. `Store.Tx` did not roll back when its function
panicked, which left the write lock held and stalled every later write for
the busy timeout and then failed it; it now always rolls back (tested in
`internal/store`).

**Concurrency.** Shared in-memory state (SRP challenges, failure counters,
rate-limit buckets, used WebAuthn challenges) sits behind one mutex, and every
map is bounded or pruned. No races under `-race`. This state is per process,
so the server is single-instance by design.

**Context and cancellation.** No request context reaches the database (noctx,
425 call sites). Long queries keep running after the client has gone.

**Logging.** `log/slog` text handler. Only internal errors and a few
background events are logged; there is no access log and no request ID. A handler
panic is now recovered in `ServeHTTP`, logged with its stack and answered
with a JSON `500` (it used to drop the connection). Recommendation: request IDs
and an optional access log.

**Configuration.** Flags with environment-variable fallbacks in
`cmd/vaultdrive`, passed as a `server.Config` struct whose zero values mean
the documented defaults. Clear and tested.

**HTTP server.** `ReadHeaderTimeout` is set, and `IdleTimeout` (2 minutes) now
closes idle keep-alive connections. There is deliberately no read or write
timeout, since block transfers can be slow.
