.PHONY: build run desktop build-desktop test test-desktop test-lan check release

build:
	mkdir -p dist
	go build -mod=readonly -trimpath -o dist/yoone .

run:
	go run .

build-desktop:
	mkdir -p dist
	cd desktop && go build -mod=readonly -trimpath -o ../dist/yoone-desktop .

desktop: build-desktop
	./dist/yoone-desktop

test:
	go test -race ./...
	go vet ./...

test-desktop:
	cd desktop && go test -tags ci ./... && go vet -tags ci ./...

test-lan:
	YOONE_LAN_TEST=1 go test -v -count=1 -run '^TestLAN$$' ./internal/yoone

check: test test-desktop
	go mod tidy -diff
	cd desktop && go mod tidy -diff
	@files=$$(gofmt -l *.go internal/yoone/*.go desktop/*.go); \
	if [ -n "$$files" ]; then echo "Run gofmt on $$files"; exit 1; fi

release:
	mkdir -p dist
	for os in darwin linux; do \
	  for arch in arm64 amd64; do \
	    CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -mod=readonly -trimpath -ldflags="-s -w" -o dist/yoone-$$os-$$arch . || exit 1; \
	  done; \
	done
	cd dist && shasum -a 256 yoone-darwin-* yoone-linux-* > SHA256SUMS
