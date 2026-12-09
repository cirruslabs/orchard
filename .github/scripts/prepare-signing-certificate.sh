#!/usr/bin/env bash
set -euo pipefail
umask 077

: "${MACOS_SIGN_P12:?}"
: "${MACOS_SIGN_PASSWORD:?}"
: "${RUNNER_TEMP:?}"

stage=$(mktemp -d "${RUNNER_TEMP}/orchard-signing.XXXXXX")
trap 'rm -rf "$stage"' EXIT

# Quill needs the full chain to encode the Developer ID intermediate as certificate 1.
# https://github.com/anchore/quill/issues/945
curl --fail --location --silent --show-error \
  https://www.apple.com/appleca/AppleIncRootCertificate.cer \
  --output "$stage/root.cer"
printf '%s  %s\n' \
  b0b1730ecbc7ff4505142c49f1295e6eda6bcaed7e2c68c5be91b5a11001f024 \
  "$stage/root.cer" | sha256sum --check
openssl x509 -inform DER -in "$stage/root.cer" -out "$stage/root.pem"

printf '%s' "$MACOS_SIGN_P12" | base64 --decode > "$stage/input.p12"
# Keep the private key encrypted while rebuilding the existing identity's chain.
openssl pkcs12 -legacy -in "$stage/input.p12" -clcerts \
  -passin env:MACOS_SIGN_PASSWORD -passout env:MACOS_SIGN_PASSWORD \
  -out "$stage/identity.pem"
openssl pkcs12 -legacy -in "$stage/input.p12" -cacerts -nokeys \
  -passin env:MACOS_SIGN_PASSWORD -out "$stage/issuers.pem"
# Apple code-signing extensions are handled by Quill and macOS, not OpenSSL.
openssl verify -ignore_critical -CAfile "$stage/root.pem" \
  -untrusted "$stage/issuers.pem" "$stage/identity.pem"
cat "$stage/root.pem" >> "$stage/issuers.pem"
openssl pkcs12 -export -certfile "$stage/issuers.pem" \
  -in "$stage/identity.pem" \
  -passin env:MACOS_SIGN_PASSWORD -passout env:MACOS_SIGN_PASSWORD \
  -out "$stage/complete.p12"
install -m 600 "$stage/complete.p12" "$RUNNER_TEMP/orchard-signing.p12"
