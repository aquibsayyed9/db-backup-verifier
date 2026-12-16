.PHONY: test vet cover cover-html cover-threshold

test:
	go test ./...

vet:
	go vet ./...

cover:
	go test -coverprofile=coverage.out ./internal/...
	go tool cover -func=coverage.out

cover-html:
	go test -coverprofile=coverage.out ./internal/...
	go tool cover -html=coverage.out

cover-threshold:
	@go test -coverprofile=coverage.out ./internal/... >/dev/null
	@total=$$(go tool cover -func=coverage.out | awk '/^total:/{print $$3}' | tr -d '%'); \
	echo "total coverage: $$total%"; \
	if [ $$(echo "$$total < 80" | bc) -eq 1 ]; then echo "FAIL: coverage below 80%"; exit 1; fi; \
	echo "PASS: coverage >= 80%"
