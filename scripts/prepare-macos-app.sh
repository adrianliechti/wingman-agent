#!/bin/sh
set -eu

bundle=${1:?missing app bundle path}
identity=${WINGMAN_MACOS_SIGN_IDENTITY:-}
keychain="$HOME/Library/Keychains/login.keychain-db"
pin="$HOME/Library/Application Support/Wingman Agent/local-signing-identity"

# Keep one signing key per user across local builds. Only the
# certificate fingerprint is saved outside the login Keychain.
create_signing_identity() (
  umask 077
  name="Wingman Agent Local Development"
  if /usr/bin/security find-certificate -c "$name" "$keychain" >/dev/null 2>&1; then
    echo "Existing $name certificate found. Set WINGMAN_MACOS_SIGN_IDENTITY to its fingerprint." >&2
    exit 1
  fi

  echo "Creating $name in the login Keychain." >&2
  mkdir -p "$(dirname "$pin")"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  trap 'exit 1' HUP INT TERM
  cat > "$tmp/signing.cnf" <<EOF
[req]
distinguished_name = dn
prompt = no
x509_extensions = signing
[dn]
CN = $name
[signing]
basicConstraints = critical,CA:false
keyUsage = critical,digitalSignature
extendedKeyUsage = critical,codeSigning
EOF
  /usr/bin/openssl req -config "$tmp/signing.cnf" -x509 -newkey rsa:3072 -sha256 -days 3650 \
    -nodes -keyout "$tmp/identity.pem" -out "$tmp/cert.pem"
  cat "$tmp/cert.pem" >> "$tmp/identity.pem"
  fingerprint=$(/usr/bin/openssl x509 -in "$tmp/cert.pem" -noout -fingerprint -sha1 | cut -d= -f2 | tr -d ':')
  test "${#fingerprint}" -eq 40
  /usr/bin/security import "$tmp/identity.pem" -f pemseq -x -T /usr/bin/codesign -k "$keychain"
  printf '%s\n' "$fingerprint" > "$pin"
)

read_fingerprint() {
  fingerprint=$(cat "$1")
  if [ "${#fingerprint}" -ne 40 ] || ! printf '%s\n' "$fingerprint" | grep -Eq '^[0-9A-Fa-f]{40}$'; then
    echo "Invalid signing identity in $1" >&2
    exit 1
  fi
  printf '%s\n' "$fingerprint"
}

# Never generate a substitute key or fall back to ad hoc signing for a release.
if [ "${2:-}" = "--release" ]; then
  identity=$(read_fingerprint "$(dirname "$0")/macos-release-identity")
fi
set --
if [ -z "$identity" ]; then
  if [ ! -e "$pin" ] && [ -z "${CI:-}" ] && [ -f "$keychain" ] &&
     [ -x /usr/bin/codesign ] && [ -x /usr/bin/openssl ] && [ -x /usr/bin/security ]; then
    create_signing_identity
  fi
  if [ -e "$pin" ]; then
    identity=$(read_fingerprint "$pin")
    set -- --keychain "$keychain"
  else
    echo "Signing ad hoc. macOS may require new permissions after a rebuild." >&2
    identity=-
  fi
fi

# Both Task and GoReleaser run this before copying or archiving the app.
plutil -replace NSScreenCaptureUsageDescription -string \
  "Computer Use shares screenshots of the window or display you select with the model in this chat." \
  "$bundle/Contents/Info.plist"
/usr/bin/codesign --force "$@" --sign "$identity" "$bundle"
/usr/bin/codesign --verify --strict "$bundle"
