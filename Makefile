.PHONY: test coverage

test:
	go test ./...

# Re-run the contract tests while recording which routes answered, then
# regenerate docs/inventory/coverage.md and the table in README.md.
coverage:
	rm -f docs/inventory/tested.txt
	VAULTDRIVE_RECORD_ROUTES=$(CURDIR)/docs/inventory/tested.txt go test -count=1 ./internal/server/
	sort -u -o docs/inventory/tested.txt docs/inventory/tested.txt
	go run ./tools/coverage
