#!/bin/sh
# Install an OFR release into the current user's bin directory.
set -eu

fail() {
    echo "ofr install: $*" >&2
    exit 1
}

fetch() {
    case "$source" in
        https://*) curl --proto '=https' --proto-redir '=https' -fsSL "$source/$1" -o "$tmp/$1" ;;
        *://*) fail "Use an HTTPS URL or a local directory." ;;
        *) cp "$source/$1" "$tmp/$1" ;;
    esac
}

main() {
    source=https://github.com/Sparta-AI-Dev/open-factory-runtime/releases/latest/download
    dest=${OFR_INSTALL_DIR:-"$HOME/.local/bin"}
    case "$#" in
        0) ;;
        2) [ "$1" = --from ] && [ -n "$2" ] || fail "Usage: sh install.sh [--from DIRECTORY_OR_HTTPS_URL]"
           source=${2%/} ;;
        *) fail "Usage: sh install.sh [--from DIRECTORY_OR_HTTPS_URL]" ;;
    esac

    case "$(uname -s)" in
        Darwin) os=darwin ;;
        Linux) os=linux ;;
        *) fail "On Windows, download the Windows ZIP from GitHub Releases." ;;
    esac
    case "$(uname -m)" in
        x86_64|amd64) arch=amd64 ;;
        arm64|aarch64) arch=arm64 ;;
        *) fail "Unsupported processor: $(uname -m)" ;;
    esac
    file=ofr-$os-$arch.tar.gz
    mkdir -p "$dest"
    [ ! -d "$dest/ofr" ] || fail "$dest/ofr is a directory."
    tmp=$(mktemp -d "$dest/.ofr-install.XXXXXX")
    trap 'rm -rf "$tmp"' EXIT
    trap 'exit 1' HUP INT TERM
    fetch SHA256SUMS
    fetch "$file"
    expected=$(awk -v file="$file" '$2 == file {print $1}' "$tmp/SHA256SUMS")
    [ "${#expected}" -eq 64 ] || fail "Missing or invalid checksum for $file."
    if command -v sha256sum >/dev/null; then
        actual=$(sha256sum < "$tmp/$file")
    elif command -v shasum >/dev/null; then
        actual=$(shasum -a 256 < "$tmp/$file")
    else
        fail "Install sha256sum or shasum first."
    fi
    [ "${actual%% *}" = "$expected" ] || fail "Checksum mismatch for $file."
    tar -xOzf "$tmp/$file" ofr > "$tmp/ofr"
    chmod 755 "$tmp/ofr"
    "$tmp/ofr" --version
    mv -f "$tmp/ofr" "$dest/ofr"
    echo "Installed $dest/ofr"
    case ":$PATH:" in
        *":$dest:"*) ;;
        *) echo "Add $dest to your PATH to use ofr from any directory." ;;
    esac
    if ! command -v git >/dev/null; then
        echo "Install Git before running a factory." >&2
    fi
}

main "$@"
