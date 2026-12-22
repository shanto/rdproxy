#!/bin/sh
# Build a Debian/Ubuntu .deb for rdproxy using only Go and dpkg-deb.
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/../.." && pwd)

VERSION=${VERSION:-$(sed -n '1s/^rdproxy (\([^)]*\)).*/\1/p' "$SCRIPT_DIR/changelog")}
if [ -z "$VERSION" ]; then
    echo "Could not determine version from $SCRIPT_DIR/changelog" >&2
    exit 1
fi

GOARCH=${GOARCH:-$(go env GOARCH)}
case "$GOARCH" in
    amd64|arm64|arm|ppc64le|riscv64|s390x)
        ARCH=${ARCH:-$GOARCH}
        ;;
    386)
        ARCH=${ARCH:-i386}
        ;;
    *)
        ARCH=${ARCH:-$(dpkg --print-architecture)}
        ;;
esac

OUT_DIR=${OUT_DIR:-"$REPO_ROOT/dist"}
OUTPUT="$OUT_DIR/rdproxy_${VERSION}_${ARCH}.deb"
STAGE=$(mktemp -d "${TMPDIR:-/tmp}/rdproxy-deb.XXXXXX")
trap 'rm -rf "$STAGE"' EXIT INT TERM
chmod 0755 "$STAGE"

install -d "$STAGE/DEBIAN" \
    "$STAGE/usr/bin" \
    "$STAGE/usr/lib/systemd/system" \
    "$STAGE/etc/valkey" \
    "$STAGE/usr/share/doc/rdproxy"

CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH" \
    go build -C "$REPO_ROOT" -trimpath -ldflags="-s -w" \
    -o "$STAGE/usr/bin/rdproxy" .

install -m0644 "$SCRIPT_DIR/rdproxy.service" "$STAGE/usr/lib/systemd/system/rdproxy.service"
install -m0644 "$SCRIPT_DIR/rdproxy.conf" "$STAGE/etc/valkey/rdproxy.conf"
install -m0644 "$SCRIPT_DIR/copyright" "$STAGE/usr/share/doc/rdproxy/copyright"
gzip -9nc "$SCRIPT_DIR/changelog" > "$STAGE/usr/share/doc/rdproxy/changelog.Debian.gz"
chmod 0644 "$STAGE/usr/share/doc/rdproxy/changelog.Debian.gz"

INSTALLED_SIZE=$(du -sk "$STAGE" | cut -f1)
sed -e "s/@VERSION@/$VERSION/g" \
    -e "s/@ARCH@/$ARCH/g" \
    -e "s/@INSTALLED_SIZE@/$INSTALLED_SIZE/g" \
    "$SCRIPT_DIR/control.in" > "$STAGE/DEBIAN/control"

printf '%s\n' /etc/valkey/rdproxy.conf > "$STAGE/DEBIAN/conffiles"
install -m0755 "$SCRIPT_DIR/postinst" "$STAGE/DEBIAN/postinst"
install -m0755 "$SCRIPT_DIR/prerm" "$STAGE/DEBIAN/prerm"
install -m0755 "$SCRIPT_DIR/postrm" "$STAGE/DEBIAN/postrm"

install -d "$OUT_DIR"
dpkg-deb --build --root-owner-group "$STAGE" "$OUTPUT"
echo "$OUTPUT"
