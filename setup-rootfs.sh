#!/usr/bin/env bash
# Downloads and extracts an Alpine Linux mini root filesystem into ./rootfs
set -euo pipefail

ALPINE_BRANCH="v3.25"
ALPINE_VERSION="3.25.0"

# Pick the right download for this CPU type
case "$(uname -m)" in
  x86_64)  ARCH="x86_64" ;;
  aarch64) ARCH="aarch64" ;;
  *) echo "Unsupported CPU type: $(uname -m)"; exit 1 ;;
esac

FILE="alpine-minirootfs-${ALPINE_VERSION}-${ARCH}.tar.gz"
URL="https://dl-cdn.alpinelinux.org/alpine/${ALPINE_BRANCH}/releases/${ARCH}/${FILE}"

# Do not overwrite an existing filesystem
if [ -d rootfs ] && [ -n "$(ls -A rootfs 2>/dev/null)" ]; then
  echo "rootfs/ already exists and is not empty."
  echo "Delete it first (sudo rm -rf rootfs) if you want to start fresh."
  exit 1
fi

echo "Downloading ${FILE} ..."
wget -q --show-progress -O "${FILE}" "${URL}"
wget -q -O "${FILE}.sha256" "${URL}.sha256"

echo "Verifying checksum ..."
sha256sum -c "${FILE}.sha256"

echo "Extracting into ./rootfs ..."
mkdir -p rootfs
sudo tar -xzf "${FILE}" -C rootfs
sudo chown -R 100000:100000 rootfs

rm -f "${FILE}" "${FILE}.sha256"
echo "Done. Now run: sudo ./container run /bin/sh"
