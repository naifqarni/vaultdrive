.PHONY: test test-backends test-one-conn coverage lint race race-pr cover fuzz quality upgrade-test dist check-pinned

# Statement coverage may not fall below this (see docs/quality.md). Raise it
# when coverage rises; never lower it to make a PR pass.
COVER_MIN ?= 78
FUZZTIME ?= 30s
FUZZPKGS ?= ./internal/server ./internal/rts ./internal/calrecur
GOLANGCI_LINT ?= golangci-lint

# The server package alone takes close to go test's default 10 minutes on a
# CI runner, so the limit is raised here, as for the targets below.
test:
	go test -timeout 20m ./...

# Run the contract tests on other storage backends: Postgres when
# VAULTDRIVE_TEST_POSTGRES is a postgres:// URL, and S3 when VAULTDRIVE_TEST_S3
# is an s3:// URL, "fake" (the default here) for an in-process fake S3, or
# "mirror" for blocks mirrored to a directory and the fake S3.
# See docs/storage.md. The server package takes most of go test's default
# 10 minutes on Postgres, so the limit is raised here.
VAULTDRIVE_TEST_S3 ?= fake
test-backends:
	VAULTDRIVE_TEST_S3='$(VAULTDRIVE_TEST_S3)' go test -count=1 -timeout 30m ./internal/store/ ./internal/blobstore/... ./internal/backup/ ./internal/server/ ./cmd/vaultdrive/

# Re-run the contract tests while recording which routes answered, then
# regenerate docs/inventory/coverage.md and the table in README.md.
coverage:
	rm -f docs/inventory/tested.txt
	VAULTDRIVE_RECORD_ROUTES=$(CURDIR)/docs/inventory/tested.txt go test -count=1 -timeout 20m ./internal/server/
	sort -u -o docs/inventory/tested.txt docs/inventory/tested.txt
	go run ./tools/coverage

# Lint with .golangci.yml. CI installs the version named in ci.yml.
# The server tests with a single database connection: a handler that holds
# a connection (an open transaction or rows) and asks for another blocks,
# and a watchdog fails the run with every goroutine's stack. Under load such
# a handler exhausts the pool and freezes the server. The same run replays
# every transaction (runs it twice, the first time rolled back), which fails
# a transaction function that is not safe to retry (docs/storage.md).
test-one-conn:
	GOTRACEBACK=all VAULTDRIVE_TEST_ONE_CONN=1 VAULTDRIVE_TEST_TX_REPLAY=1 go test -count=1 -timeout 20m ./internal/server/

lint:
	$(GOLANGCI_LINT) run ./...

# The race detector over everything. Slow (about 20 minutes, since SRP's
# bcrypt crawls under -race), so CI runs it nightly.
race:
	go test -race -count=1 -timeout 60m ./...

# The race detector as run on every pull request: every package but the
# server, plus the server's concurrency tests and fuzz seeds.
race-pr:
	go test -race -count=1 $$(go list ./... | grep -v '/internal/server$$')
	go test -race -count=1 -run 'Concurren|TestGCCustomTTLAndRun|^Fuzz' ./internal/server/

# Statement coverage per package, failing below COVER_MIN. Coverage makes the
# server package take about 560 of go test's default 600 seconds on CI, so
# the limit is raised here.
cover:
	go test -count=1 -timeout 30m -skip '^Fuzz' -coverpkg=./cmd/...,./internal/... -coverprofile=cover.out \
		$$(go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./...)
	go run ./tools/covercheck -profile cover.out -min $(COVER_MIN)

# Run every fuzz target for FUZZTIME each.
fuzz:
	@set -e; for pkg in $(FUZZPKGS); do \
		for t in $$(go test -list '^Fuzz' $$pkg | grep '^Fuzz'); do \
			echo "== $$pkg $$t"; \
			go test $$pkg -run '^$$' -fuzz "^$$t$$" -fuzztime $(FUZZTIME); \
		done; \
	done

quality: lint race-pr cover

# Upgrade test: run the previous release (FROM, default the newest release tag
# before HEAD), fill it with data, upgrade to this checkout and check the data.
# DB=postgres://... runs it on Postgres. See docs/releasing.md.
upgrade-test:
	tools/upgradetest/run.sh

# Reproducible release archives and SHA256SUMS in dist/ (VERSION=v1.2.3).
VERSION ?= v0.0.0-dev
dist:
	tools/release/build.sh $(VERSION) dist

# Every GitHub Action and Dockerfile base image pinned by digest.
check-pinned:
	tools/release/check-pinned.sh
