#!/usr/bin/env fish
# Adapted from friendlyventures/pepper-rss (MIT).
# Cross-build one static Linux executable, including Iroh and timezone data.
cd (dirname (status filename))/..; or exit 1
mkdir -p build; or exit 1
set target x86_64-unknown-linux-musl
set unwind (rustc --print target-libdir --target $target)/self-contained/libunwind.a
if not test -f "$unwind"
    echo "Install the Rust target with rustup target add $target" >&2
    exit 1
end
if not test -x build/toolchain/bin/python
    uv venv build/toolchain; or exit 1
end
uv pip install --python build/toolchain/bin/python 'ziglang==0.14.1'; or exit 1
set -lx PARCEL_ZIG (realpath build/toolchain/lib/python*/site-packages/ziglang/zig); or exit 1
printf '#!/bin/sh\nexec "$PARCEL_ZIG" cc "$@" -target x86_64-linux-musl\n' > build/cc; or exit 1
printf '#!/bin/sh\nexec "$PARCEL_ZIG" ar "$@"\n' > build/ar; or exit 1
chmod +x build/cc build/ar; or exit 1
set -lx CC_x86_64_unknown_linux_musl "$PWD/build/cc"
set -lx AR_x86_64_unknown_linux_musl "$PWD/build/ar"
# Keep the two builds sequential and respect a single-job override.
set jobs 2
if test "$CARGO_BUILD_JOBS" = 1; or test "$GOMAXPROCS" = 1
    set jobs 1
end
cargo build --jobs $jobs --locked --release --manifest-path transport/Cargo.toml --target-dir transport/target --target $target; or exit 1
env GOMAXPROCS=$jobs CGO_ENABLED=1 CC="$PWD/build/cc" GOOS=linux GOARCH=amd64 go build -p $jobs -tags 'netgo,osusergo,timetzdata,iroh,parcel_musl' -trimpath -ldflags '-s -w -linkmode external -extldflags "-static '"$unwind"'"' -o build/parcel ./cmd/parcel; or exit 1
file build/parcel
shasum -a 256 build/parcel
