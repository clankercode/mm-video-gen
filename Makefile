.PHONY: all build test clean install daemon cli

BASEDIR := $(HOME)/.local/share/mm-video-gen
BINDIR := $(BASEDIR)/bin
UNITFILE := $(HOME)/.config/systemd/user/mm-video-gen.service

all: build

build:
	@mkdir -p bin
	cd cmd/daemon && go build -o ../../bin/mm-video-gend .
	cd cmd/cli && go build -o ../../bin/mm-video-gen .

clean:
	rm -rf bin/ mm-video-gen

test:
	go test ./...

install: build
	install -Dm755 bin/mm-video-gend $(BINDIR)/mm-video-gend
	install -Dm755 bin/mm-video-gen $(BINDIR)/mm-video-gen
	install -Dm644 mm-video-gen.service $(UNITFILE)

enable:
	systemctl --user daemon-reload
	systemctl --user enable --now mm-video-gen

disable:
	systemctl --user stop mm-video-gen
	systemctl --user disable mm-video-gen

fmt:
	go fmt ./...

lint:
	golangci-lint run || true
