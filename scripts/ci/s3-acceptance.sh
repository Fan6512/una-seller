#!/usr/bin/env bash
# Disposable real S3 contract test. No production secrets or endpoints.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
work="$(mktemp -d)"
server_pid=""
cleanup() {
  if [[ -n "$server_pid" ]]; then
    kill "$server_pid" 2>/dev/null || true
    wait "$server_pid" 2>/dev/null || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT
mkdir -p "$work/certs"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 \
  -subj '/CN=127.0.0.1' -addext 'subjectAltName=IP:127.0.0.1' \
  -addext 'basicConstraints=critical,CA:TRUE' \
  -keyout "$work/certs/private.key" -out "$work/certs/public.crt" >/dev/null 2>&1
chmod 600 "$work/certs/private.key"
export TEST_MEDIA_S3_ACCESS_KEY="una-test-$(openssl rand -hex 8)"
export TEST_MEDIA_S3_SECRET_KEY="$(openssl rand -hex 32)"
export MINIO_ROOT_USER="$TEST_MEDIA_S3_ACCESS_KEY"
export MINIO_ROOT_PASSWORD="$TEST_MEDIA_S3_SECRET_KEY"
# Official upstream source commit, not an unauthenticated third-party image.
# Build in a separate module context; never modify UNA Seller's module files.
revision='0d7408fc9969caf07de6a8c3a84f9fbb10a6739e'
mkdir -p "$work/bin" "$work/data"
GOBIN="$work/bin" go install "github.com/minio/minio@$revision"
go version -m "$work/bin/minio" | grep -F 'github.com/minio/minio'
sha256sum "$work/bin/minio"
# A fresh runner uses a dedicated loopback port; refuse a collision.
port=127.0.0.1:19000
if curl --silent --max-time 1 "http://$port/" >/dev/null; then
  echo 'Disposable S3 port already occupied'
  exit 1
fi
export TEST_MEDIA_S3_ENDPOINT="https://$port"
"$work/bin/minio" server "$work/data" --certs-dir "$work/certs" --address "$port" --console-address '127.0.0.1:19001' >"$work/server.log" 2>&1 &
server_pid=$!
export TEST_MEDIA_S3_BUCKET="una-seller-test-$(openssl rand -hex 8)"
export TEST_MEDIA_S3_REGION=us-east-1
export TEST_MEDIA_S3_DISPOSABLE=1
# Trust only the ephemeral local test certificate for this subprocess.
export SSL_CERT_FILE="$work/certs/public.crt"
ready=0
for attempt in $(seq 1 30); do
  if curl --silent --fail --max-time 2 --cacert "$SSL_CERT_FILE" "$TEST_MEDIA_S3_ENDPOINT/minio/health/ready" >/dev/null; then
    ready=1
    break
  fi
  kill -0 "$server_pid" 2>/dev/null || { echo 'Disposable S3 process exited'; exit 1; }
  sleep 1
done
[[ "$ready" == 1 ]] || { echo 'Disposable S3 server not ready'; exit 1; }
cd "$root/backend"
go test -v -count=1 -timeout=120s -run '^TestDisposableS3PrivateRoundTrip$' ./internal/media | tee "$work/acceptance.log"
# A skipped or missing test cannot satisfy this gate.
grep -q '^--- PASS: TestDisposableS3PrivateRoundTrip ' "$work/acceptance.log"

# Reuse the same verified disposable bucket and PG17 service for the HTTP path.
go test -v -count=1 -timeout=90s -run '^TestDisposableCopyImageHTTPUpload$' ./internal/httpapi | tee "$work/http-acceptance.log"
grep -q '^--- PASS: TestDisposableCopyImageHTTPUpload ' "$work/http-acceptance.log"
