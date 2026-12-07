.PHONY: check fmt vet test test-race cover vet-cross clean

check: fmt vet test

fmt:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "Unformatted files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

vet:
	CGO_ENABLED=0 go vet ./...

test:
	CGO_ENABLED=0 go test ./...

test-race:
	go test -race -cover ./...

cover:
	CGO_ENABLED=0 go test -cover ./...

vet-cross:
	@for os in darwin linux windows; do \
		for arch in amd64 arm64; do \
			echo "go vet $$os/$$arch"; \
			GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 go vet ./... || exit 1; \
		done; \
	done

clean:
	rm -rf .cache coverage.txt *.test *.out
