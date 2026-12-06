.PHONY: build sign guest test clean

BINARY := bin/hardshell
ENTITLEMENTS := entitlements.plist

build:
	@mkdir -p bin
	go build -o $(BINARY) ./cmd/hardshell
	codesign --entitlements $(ENTITLEMENTS) --force -s - $(BINARY)

guest:
	python3 guest/build_alpine.py

test:
	go test -v -exec "$(CURDIR)/scripts/sign_and_run.sh" ./...

clean:
	rm -rf bin guest/out "$(HOME)/.cache/hardshell/images"

.PHONY: guest-base
guest-base:
	python3 guest/build_alpine.py --base-only "$(CURDIR)/guest/out/base"
