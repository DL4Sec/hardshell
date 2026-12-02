.PHONY: build sign guest test clean

BINARY := bin/agentbox
ENTITLEMENTS := entitlements.plist

build:
	@mkdir -p bin
	go build -o $(BINARY) ./cmd/agentbox
	codesign --entitlements $(ENTITLEMENTS) --force -s - $(BINARY)

guest:
	./guest/build_alpine.sh

test:
	go test -v -exec "$(CURDIR)/scripts/sign_and_run.sh" ./...

clean:
	rm -rf bin guest/out "$(HOME)/.cache/agentbox/images"

.PHONY: guest-base
guest-base:
	./guest/build_alpine.sh --base-only "$(CURDIR)/guest/out/base"
