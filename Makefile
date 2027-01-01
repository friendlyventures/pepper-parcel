ifeq ($(shell uname -s),Darwin)
export CC := /usr/bin/clang
export CARGO_TARGET_AARCH64_APPLE_DARWIN_LINKER := $(CC)
export CARGO_TARGET_X86_64_APPLE_DARWIN_LINKER := $(CC)
# Keep native Rust dependencies from defaulting to a newer SDK than
# the host used for the final Go link. Respect a user-selected target.
MACOSX_DEPLOYMENT_TARGET ?= 13.0
RUST_ENV := MACOSX_DEPLOYMENT_TARGET=$(MACOSX_DEPLOYMENT_TARGET)
endif

build:
	$(RUST_ENV) cargo build --locked --release --manifest-path transport/Cargo.toml --target-dir transport/target
	CGO_ENABLED=1 go build -trimpath -tags iroh -o parcel ./cmd/parcel

build-linux-amd64:
	fish scripts/build-linux-amd64.fish

test:
	go test ./...

check: test
	go vet ./...

.PHONY: build build-linux-amd64 test check
