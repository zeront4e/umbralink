#!/usr/bin/env bash
#
# setup-signing-key.sh - generate the Android release signing key + certificate.
#
# Run this ONCE per project. The private key signs the release APK (the APK
# signer is what Android and F-Droid use to identify the app and to accept
# in-place updates); it must never be committed and must never be rotated
# without users uninstalling/reinstalling the app. Store it as CI secrets so
# release automation can sign the APK.
#
# build-android.sh reads the key/cert from ./android-signing by default, or
# from the --key/--cert flags. In GitHub Actions the release workflow decodes
# them from the ANDROID_SIGNING_KEY / ANDROID_SIGNING_CERT secrets.
#
# Usage:
#   ./build/setup-signing-key.sh [--out DIR] [--cn NAME]
#
# Generates (default DIR: ./android-signing, mode 0700):
#   release-key.pk8    private key, PKCS#8 DER   (apksigner --key)
#   release-cert.pem   self-signed certificate   (apksigner --cert)
#   release-key.b64    base64 of release-key.pk8 (ready for `gh secret set`)
#   release-cert.b64   base64 of release-cert.pem
#
# It prints the certificate's SHA-256 fingerprint — that is the APK signer
# fingerprint shown by `apksigner verify --print-certs` and recorded in the
# F-Droid repository index.
#
set -euo pipefail

OUT="./android-signing"
CN="umbralink"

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
chmod 700 "$OUT"

if [[ -e "$OUT/release-key.pk8" || -e "$OUT/release-cert.pem" ]]; then
  echo "error: $OUT already contains a signing key/cert; refusing to overwrite." >&2
  echo "       Pick a fresh --out directory, or delete the old files first." >&2
  exit 1
fi

openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:4096 -out "$OUT/release-key.pem" 2>/dev/null
openssl req -new -x509 -key "$OUT/release-key.pem" -out "$OUT/release-cert.pem" \
  -days 36500 -subj "/CN=$CN" 2>/dev/null
openssl pkcs8 -topk8 -nocrypt -in "$OUT/release-key.pem" -outform DER -out "$OUT/release-key.pk8"
rm -f "$OUT/release-key.pem"

openssl base64 -A -in "$OUT/release-key.pk8" > "$OUT/release-key.b64"
openssl base64 -A -in "$OUT/release-cert.pem" > "$OUT/release-cert.b64"

FPR="$(openssl x509 -in "$OUT/release-cert.pem" -outform DER | openssl dgst -sha256 | awk '{print $NF}')"

cat <<EOF
Android release signing key created in $OUT (do NOT commit this directory):

  $OUT/release-key.pk8    private key (PKCS#8 DER)
  $OUT/release-cert.pem   self-signed certificate (PEM)
  $OUT/release-key.b64    base64 private key
  $OUT/release-cert.b64   base64 certificate

APK signer certificate fingerprint (SHA-256):

  $FPR

Store the key and certificate as GitHub Actions secrets:

  gh secret set ANDROID_SIGNING_KEY  < "$OUT/release-key.b64"
  gh secret set ANDROID_SIGNING_CERT < "$OUT/release-cert.b64"

Without the gh CLI: create the two repository secrets in
Settings -> Secrets and variables -> Actions and paste in the contents of
$OUT/release-key.b64 and $OUT/release-cert.b64.

Keep this key backed up and unchanged across releases: switching to a different
key changes the APK signature, so existing installs must be uninstalled before
they can install an APK signed with the new key.
EOF
