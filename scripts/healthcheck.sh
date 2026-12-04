#!/bin/sh
set -eu

if [ -n "${TLS_CERT_FILE:-}" ]; then
    host="${TLS_HEALTHCHECK_HOST:-localhost}"
    exec curl --fail --silent --show-error --noproxy '*' \
        --cacert "$TLS_CERT_FILE" \
        --resolve "$host:${PORT:-3000}:127.0.0.1" \
        "https://$host:${PORT:-3000}/api/status"
fi
exec curl --fail --silent --show-error --noproxy '*' "http://127.0.0.1:${PORT:-3000}/api/status"
