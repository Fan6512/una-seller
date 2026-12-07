#!/usr/bin/env bash
# Disposable real S3 contract test. No production secrets or endpoints.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
work="$(mktemp -d)"
container=""
cleanup() {
  if [[ -n "$container" ]]; then
    docker rm -f "$container" >/dev/null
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
image='quay.io/minio/minio:RELEASE.2025-04-22T22-12-26Z'
docker pull "$image"
docker image inspect --format '{{json .RepoDigests}}' "$image"
container="$(docker run -d --rm -p 127.0.0.1::9000 \
  --mount "type=bind,src=$work/certs,dst=/certs,readonly" \
  --tmpfs /data:rw,size=256m \
  -e MINIO_ROOT_USER -e MINIO_ROOT_PASSWORD \
  "$image" server /data --certs-dir /certs --address ':9000')"
port="$(docker port "$container" 9000/tcp)"
[[ "$port" =~ ^127\.0\.0\.1:[0-9]+$ ]]
export TEST_MEDIA_S3_ENDPOINT="https://$port"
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
  sleep 1
done
[[ "$ready" == 1 ]] || { echo 'Disposable S3 server not ready'; exit 1; }
cd "$root/backend"
go test -v -count=1 -timeout=120s -run '^TestDisposableS3PrivateRoundTrip$' ./internal/media | tee "$work/acceptance.log"
# A skipped or missing test cannot satisfy this gate.
grep -q '^--- PASS: TestDisposableS3PrivateRoundTrip ' "$work/acceptance.log"
