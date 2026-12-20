BIN := bin/go-music-player
VERSION ?= 0.1.0
PKG := ./package.sh

.PHONY: build run scan tidy test vet clean deb appimage package

build:
	go build -o $(BIN) ./cmd/go-music-player

run: build
	./$(BIN) serve

scan: build
	./$(BIN) scan

tidy:
	go mod tidy

vet:
	go vet ./...

test:
	go test ./...

deb:
	VERSION=$(VERSION) $(PKG) deb

appimage:
	VERSION=$(VERSION) $(PKG) appimage

package:
	VERSION=$(VERSION) $(PKG) all

clean:
	rm -rf bin dist go-music-player.db go-music-player.db-wal go-music-player.db-shm
