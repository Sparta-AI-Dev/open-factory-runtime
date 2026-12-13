#!/bin/sh
# Smoke-test a packaged release without Go, the source tree or a user config.
set -eu
cd "$(dirname "$0")/.."
version=${1:-dev}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
export HOME="$tmp/home"
export OFR_INSTALL_DIR="$HOME/test bin"
mkdir -p "$tmp/download" "$tmp/project"
cp dist/* "$tmp/download/"
cd "$tmp/project"
export PATH=/usr/bin:/bin
sh "$tmp/download/install.sh" --from "$tmp/download"
export PATH="$OFR_INSTALL_DIR:$PATH"
test "$(ofr --version)" = "ofr version $version"
git init -q
ofr init
test -f .factory/factory.yaml
ofr validate
ofr run "Test installation"
ofr runs | grep -q completed
git check-ignore -q .factory/.ofr/runtime.db
ofr init --template webhook -f listener
echo '{"task":"check setup"}' | ofr dispatch -f listener --provider webhook --type task --event - --delivery check-1 >/dev/null
ofr runs -f listener | grep -q completed

# A damaged release must fail before replacing a working executable.
for file in "$tmp/download/"*.tar.gz; do
    printf 'corrupt' >> "$file"
done
if sh "$tmp/download/install.sh" --from "$tmp/download" 2>"$tmp/error"; then
    echo "Installer accepted a corrupted download" >&2
    exit 1
fi
grep -q 'Checksum mismatch' "$tmp/error"
test "$(ofr --version)" = "ofr version $version"
