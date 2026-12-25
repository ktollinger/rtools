BINARY := rtools
INSTALL_DIR := $(HOME)/.local/bin
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build install test vet clean

build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/rtools

install: build
	mkdir -p $(INSTALL_DIR)
	rm -f $(INSTALL_DIR)/$(BINARY)
	cp $(BINARY) $(INSTALL_DIR)/$(BINARY)

test:
	go test -v -race ./...

vet:
	go vet ./...

clean:
	rm -f $(BINARY)
