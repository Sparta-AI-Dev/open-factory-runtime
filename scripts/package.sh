#!/bin/sh
# Produce the same files for a local distribution and a GitHub release.
set -eu
cd "$(dirname "$0")/.."
version=${1:-dev}
case "$version" in
    *[!a-zA-Z0-9.+_-]*) echo "Invalid version: $version" >&2; exit 1 ;;
esac
mkdir -p dist
work=$(mktemp -d "$PWD/dist/.package.XXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
mkdir -p "$work/assets" "$work/package/spec/upstream"
cp LICENSE NOTICE "$work/package/"
cp spec/upstream/LICENSE "$work/package/spec/upstream/"
cp scripts/Dockerfile "$work/package/"
case "$version" in
    v*) sed "s|releases/latest/download|releases/download/$version|" scripts/install.sh > "$work/assets/install.sh" ;;
    *) cp scripts/install.sh "$work/assets/" ;;
esac
chmod 755 "$work/assets/install.sh"
export CGO_ENABLED=0 COPYFILE_DISABLE=1

# Include notices for the modules linked on each platform, including Go itself.
licenses() {
    printf 'Go runtime and standard library\n'
    cat "$(go env GOROOT)/LICENSE"
    go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/ofr > "$work/modules"
    sort -u "$work/modules" > "$work/dependencies"
    while read -r module release dir; do
        [ -n "$module" ] || continue
        printf '\n\n%s %s\n' "$module" "$release"
        if [ ! -f "$dir/LICENSE" ] && [ ! -f "$dir/LICENSE.txt" ]; then
            echo "Check license for $module" >&2
            exit 1
        fi
        for notice in "$dir"/LICENSE* "$dir"/NOTICE; do
            if [ -f "$notice" ]; then cat "$notice"; fi
        done
    done < "$work/dependencies"
}

for target in darwin-amd64 darwin-arm64 linux-amd64 linux-arm64 windows-amd64; do
    export GOOS=${target%-*} GOARCH=${target#*-}
    echo "Building ofr $version for $target"
    exe=ofr
    if [ "$GOOS" = windows ]; then exe=ofr.exe; fi
    go build -trimpath -buildvcs=false -ldflags="-s -w -X main.version=$version" -o "$work/package/$exe" ./cmd/ofr
    licenses > "$work/package/THIRD_PARTY_LICENSES.txt"
    (
        cd "$work/package"
        set -- "$exe" LICENSE NOTICE spec/upstream/LICENSE THIRD_PARTY_LICENSES.txt
        if [ "$GOOS" = linux ]; then set -- "$@" Dockerfile; fi
        if [ "$GOOS" = windows ]; then
            zip -q -X "../assets/ofr-$target.zip" "$@"
        else
            tar -czf "../assets/ofr-$target.tar.gz" "$@"
        fi
    )
done
(
    cd "$work/assets"
    if command -v sha256sum >/dev/null; then
        sha256sum install.sh *.tar.gz *.zip > SHA256SUMS
    else
        shasum -a 256 install.sh *.tar.gz *.zip > SHA256SUMS
    fi
)
mv "$work/assets/"* dist/
