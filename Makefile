.PHONY: test test-backends coverage

test:
	go test ./...

# Run the contract tests on other storage backends: Postgres when
# VAULTDRIVE_TEST_POSTGRES is a postgres:// URL, and S3 when VAULTDRIVE_TEST_S3
# is an s3:// URL, or "fake" (the default here) for an in-process fake S3.
# See docs/storage.md.
VAULTDRIVE_TEST_S3 ?= fake
test-backends:
	VAULTDRIVE_TEST_S3='$(VAULTDRIVE_TEST_S3)' go test -count=1 ./internal/store/ ./internal/blobstore/... ./internal/server/

# Re-run the contract tests while recording which routes answered, then
# regenerate docs/inventory/coverage.md and the table in README.md.
coverage:
	rm -f docs/inventory/tested.txt
	VAULTDRIVE_RECORD_ROUTES=$(CURDIR)/docs/inventory/tested.txt go test -count=1 ./internal/server/
	sort -u -o docs/inventory/tested.txt docs/inventory/tested.txt
	go run ./tools/coverage
