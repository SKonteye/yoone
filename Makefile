.PHONY: build run desktop build-desktop test test-desktop test-lan check release

EXE := $(shell go env GOEXE)
SHA256 := shasum -a 256
ifeq ($(EXE),.exe)
DESKTOP_FLAGS := -ldflags="-H=windowsgui"
SHA256 := sha256sum
endif

build:
	mkdir -p dist
	go build -mod=readonly -trimpath -o dist/yoone$(EXE) .

run:
	go run .

build-desktop:
	mkdir -p dist
	cd desktop && go build -mod=readonly -trimpath $(DESKTOP_FLAGS) -o ../dist/yoone-desktop$(EXE) .

desktop: build-desktop
	./dist/yoone-desktop$(EXE)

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
	for os in darwin linux windows; do \
	  ext=""; if [ "$$os" = windows ]; then ext=".exe"; fi; \
	  for arch in arm64 amd64; do \
	    CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -mod=readonly -trimpath -ldflags="-s -w" -o dist/yoone-$$os-$$arch$$ext . || exit 1; \
	  done; \
	done
	cd dist && $(SHA256) yoone-darwin-* yoone-linux-* yoone-windows-*.exe > SHA256SUMS
