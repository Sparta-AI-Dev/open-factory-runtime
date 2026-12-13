#!/bin/sh
# Exercise both sides of the boundary without a provider account.
set -eu
cd "$(dirname "$0")/.."
case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) exit 1 ;;
esac
image=ofr-release-test:$$
agent=ofr-worker-test:$$
tmp=$(mktemp -d)
listener=
cleanup() {
    if [ -n "$listener" ]; then
        kill "$listener" 2>/dev/null || true
        wait "$listener" || true
    fi
    docker image rm "$image" "$agent" >/dev/null 2>&1 || true
    rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
export OFR_INSTALL_DIR="$tmp/bin"
sh dist/install.sh --from dist
export PATH="$OFR_INSTALL_DIR:$PATH"
docker build -t "$image" - < "dist/ofr-linux-$arch.tar.gz"
mkdir "$tmp/project"
cd "$tmp/project"
container() {
    docker run --rm --network=none --user "$(id -u):$(id -g)" -v "$PWD:/project" "$image" "$@"
}
container init --template webhook
container run "Check the project"
container runs | grep -q completed
echo '{}' > "$tmp/config.yaml"
ofr_test() {
    ofr --config "$tmp/config.yaml" "$@"
}
export OFR_WEBHOOK_TOKEN="$(openssl rand -hex 24)"

# Use a stand-in for the provider CLI so no network or paid account is needed.
mkdir "$tmp/worker"
cat > "$tmp/worker/codex" <<'EOF'
#!/bin/sh
set -eu
test "$1" = exec
test "$CODEX_API_KEY" = test-only
test -z "${OFR_WEBHOOK_TOKEN:-}"
test "$(cat README.md)" = committed
grep -q 'edit the README'
echo proposed > README.md
echo "Prepared patch"
EOF
chmod +x "$tmp/worker/codex"
docker build -t "$agent" -f - "$tmp/worker" <<'EOF'
FROM alpine:3.22
COPY codex /usr/local/bin/codex
ENTRYPOINT ["false"]
EOF
git init -q
echo committed > README.md
git add README.md
git -c user.name=Test -c user.email=test@example.invalid commit -qm fixture
echo uncommitted > README.md
export CODEX_API_KEY=test-only
ofr_test run --worker engineer --agent codex --image "$agent" --repo . "edit the README" | grep 'Prepared patch'
test "$(cat README.md)" = uncommitted
grep -r -F '+proposed' .factory/.ofr/artifacts

port=${OFR_TEST_PORT:-18087}
export OFR_API_TOKEN="$(openssl rand -hex 24)"
cat > "$tmp/service.yaml" <<EOF
service:
  deployment: smoke
  clients:
    observer: {token: OFR_API_TOKEN, permissions: [read]}
storage:
  state: {path: "$tmp/state.db"}
  artifacts: {path: "$tmp/artifacts"}
image: alpine:3.22
EOF
ofr storage init --config "$tmp/service.yaml"
ofr --config "$tmp/service.yaml" start --listen "127.0.0.1:$port" &
listener=$!
url="http://127.0.0.1:$port"
curl --retry 10 --retry-connrefused --retry-delay 1 -fsS "$url/health"
send() {
    curl -fsS "$url/webhooks/task" -H "Authorization: Bearer $OFR_WEBHOOK_TOKEN" \
        -H "X-Delivery-ID: demo-1" -d '{"task":"check container handoffs"}'
}
id=$(send | tr -d '[]"')
test -n "$id"
test "$(send)" = '[]'
for i in $(seq 1 60); do
    if curl -fsS "$url/v1/runs/$id" -H "Authorization: Bearer $OFR_API_TOKEN" | grep -q '"completed"'; then
        curl -fsS "$url/v1/runs/$id/artifacts/0" -H "Authorization: Bearer $OFR_API_TOKEN" | grep -F 'reviewer [review]'
        exit 0
    fi
    sleep 1
done
curl -fsS "$url/v1/runs/$id" -H "Authorization: Bearer $OFR_API_TOKEN"
exit 1
