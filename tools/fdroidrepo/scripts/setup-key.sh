#!/usr/bin/env bash
#
# setup-key.sh - generate the F-Droid repository signing key + certificate.
#
# Run this ONCE per repository. The private key signs the repository index
# (entry.jar / index-v1.jar), not the APK; it must never be committed. Store it
# as a CI secret so release automation can sign the index.
#
# Usage:
#   scripts/setup-key.sh [--out DIR] [--cn NAME]
#
# Generates (default DIR: ./fdroid-repo-signing, mode 0700):
#   repo-key.pk8    private key, PKCS#8 DER   -> FDROID_REPO_KEY secret (base64)
#   repo-cert.pem   self-signed certificate   -> FDROID_REPO_CERT secret (base64)
#   repo-key.b64    base64 of repo-key.pk8    (ready for `gh secret set`)
#   repo-cert.b64   base64 of repo-cert.pem   (ready for `gh secret set`)
#
# It prints the certificate's SHA-256 fingerprint — that is the value the
# F-Droid client shows when a user adds the repository; put it in your README
# so users can compare it.
#
set -euo pipefail

OUT="./fdroid-repo-signing"
CN="F-Droid repository"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT="$2"; shift 2 ;;
    --cn)  CN="$2"; shift 2 ;;
    -h|--help) grep '^# ' "$0" | sed 's/^# //'; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

command -v openssl >/dev/null 2>&1 || {
  echo "error: openssl is required but was not found on PATH" >&2
  exit 1
}

umask 077
mkdir -p "$OUT"

if [[ -e "$OUT/repo-key.pk8" || -e "$OUT/repo-cert.pem" ]]; then
  echo "error: $OUT already contains a repository key/cert; refusing to overwrite." >&2
  echo "       Pick a fresh --out directory, or delete the old files first." >&2
  exit 1
fi

openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:4096 -out "$OUT/repo-key.pem" 2>/dev/null
openssl req -new -x509 -key "$OUT/repo-key.pem" -out "$OUT/repo-cert.pem" \
  -days 36500 -subj "/CN=$CN" 2>/dev/null
openssl pkcs8 -topk8 -nocrypt -in "$OUT/repo-key.pem" -outform DER -out "$OUT/repo-key.pk8"
rm -f "$OUT/repo-key.pem"

openssl base64 -A -in "$OUT/repo-key.pk8" > "$OUT/repo-key.b64"
openssl base64 -A -in "$OUT/repo-cert.pem" > "$OUT/repo-cert.b64"

FPR="$(openssl x509 -in "$OUT/repo-cert.pem" -outform DER | openssl dgst -sha256 | awk '{print $NF}')"

cat <<EOF
Repository signing key created in $OUT (do NOT commit this directory):

  $OUT/repo-key.pk8    private key (PKCS#8 DER)
  $OUT/repo-cert.pem   self-signed certificate (PEM)
  $OUT/repo-key.b64    base64 private key
  $OUT/repo-cert.b64   base64 certificate

Certificate fingerprint (SHA-256) - users compare this when adding the repo:

  $FPR

Store the key and certificate as GitHub Actions secrets:

  gh secret set FDROID_REPO_KEY  < "$OUT/repo-key.b64"
  gh secret set FDROID_REPO_CERT < "$OUT/repo-cert.b64"

Without the gh CLI: create the two repository secrets in
Settings -> Secrets and variables -> Actions and paste in the contents of
$OUT/repo-key.b64 and $OUT/repo-cert.b64.

Put the fingerprint above into your README's install instructions.
EOF
