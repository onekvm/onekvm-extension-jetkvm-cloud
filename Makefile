BINARY ?= bin/onekvm-extension-jetkvm-cloud
PREFIX ?= /usr/local
DESTDIR ?=
VERSION ?= 0.1.0-dev
ARCH ?= unknown

.PHONY: all build test install

all: build

build:
	go build -trimpath -ldflags '-s -w -X main.version=$(VERSION)' -o $(BINARY) ./cmd/onekvm-extension-jetkvm-cloud

test:
	go test ./...

install:
	test -x $(BINARY)
	install -Dm0755 $(BINARY) $(DESTDIR)$(PREFIX)/bin/onekvm-extension-jetkvm-cloud
	install -Dm0644 web/page.js $(DESTDIR)$(PREFIX)/web/page.js
	install -Dm0644 web/logo.svg $(DESTDIR)$(PREFIX)/web/logo.svg
	install -d $(DESTDIR)$(PREFIX)
	sed -e 's/@ARCH@/$(ARCH)/g' -e 's/@VERSION@/$(VERSION)/g' \
		manifest.json.in >$(DESTDIR)$(PREFIX)/manifest.json
	chmod 0644 $(DESTDIR)$(PREFIX)/manifest.json
