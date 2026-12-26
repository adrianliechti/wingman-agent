#!/bin/sh
set -eu

name='Wingman Agent'
identifier=com.adrianliechti.wingman-agent

# CLI snapshots can also be cross-compiled on a non-macOS host.
if [ "${2:-}" = snapshot ] && [ "$(uname -s)" != Darwin ]; then exit 0; fi

# Self-signed certificates are omitted by find-identity -v.
identities=$(/usr/bin/security find-identity -p codesigning)
pin=$(cat "$(dirname "$0")/macos-release-identity")
has_identity() {
  printf '%s\n' "$identities" | awk -v hash="$1" 'toupper($2) == toupper(hash) { found=1 } END { exit !found }'
}

case "${2:-development}" in
  release)
    # Publishing always requires the certificate pinned by the cask.
    identity=$pin
    ;;
  development|snapshot)
    identity=${WINGMAN_AGENT_MACOS_IDENTITY:-}
    if [ "${1:-}" = --setup ] || [ -z "$identity" ]; then
      # Prefer the pin when a local key and the release key have the same name.
      if has_identity "$pin"; then
        identity=$pin
      else
        identity=$(printf '%s\n' "$identities" | awk -F'"' -v name="$name" '
          $2 == name { split($1, fields, " "); print fields[2] }
        ' | sort -u)
      fi
    fi
    # find-certificate -c also matches longer names, including old development keys.
    if [ -z "$identity" ] && /usr/bin/security find-certificate -a -c "$name" -Z 2>/dev/null |
        grep -Fq "\"labl\"<blob>=\"$name\""; then
      echo "Cannot access the private key for $name. Check Keychain Access." >&2
      exit 1
    fi
    ;;
  *) echo "Expected development, snapshot or release." >&2; exit 1 ;;
esac

# Only the explicit setup task can create a key. A build must never rotate it.
if [ "${1:-}" = --setup ]; then
  if [ -n "$identity" ]; then
    echo "Keeping the existing $name certificate."
    exit 0
  fi

  umask 077
  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  password=$(/usr/bin/openssl rand -hex 32)
  /usr/bin/openssl req -x509 -newkey rsa:3072 -sha256 -days 3650 -passout "pass:$password" \
    -subj "/CN=$name" -keyout "$work/key.pem" -out "$work/cert.pem" \
    -addext 'basicConstraints=critical,CA:FALSE' \
    -addext 'keyUsage=critical,digitalSignature' -addext 'extendedKeyUsage=critical,codeSigning'
  /usr/bin/openssl pkcs12 -export -name "$name" -passin "pass:$password" -passout "pass:$password" \
    -inkey "$work/key.pem" -in "$work/cert.pem" -out "$work/identity.p12"
  /usr/bin/security import "$work/identity.p12" -P "$password" -x -T /usr/bin/codesign
  exit 0
fi

target=${1:?missing macOS app or CLI}
case "${target##*/}" in
  "$name.app")
    /usr/bin/codesign --verify --strict -R="identifier \"$identifier\"" "$target"
    # appbundle has no flag for this key. Editing the plist needs a new signature.
    /usr/bin/plutil -replace NSScreenCaptureUsageDescription -string \
      "Computer Use shares screenshots of the window or display you select with the model in this chat." \
      "$target/Contents/Info.plist"
    ;;
  wingman)
    identifier=$identifier.cli
    ;;
  *) echo "Unexpected signing target $target" >&2; exit 1 ;;
esac
requirement="identifier \"$identifier\""

if [ -z "$identity" ] && [ "${2:-}" != release ]; then
  echo "Using ad hoc signing. Run 'task setup:signing' once for stable local signing." >&2
  /usr/bin/codesign --force --sign - --identifier "$identifier" "$target"
  /usr/bin/codesign --verify --strict -R="$requirement" "$target"
  exit 0
fi

case "$identity" in
  *[!0-9a-fA-F]*|'') echo "Expected a single macOS signing certificate fingerprint." >&2; exit 1 ;;
esac
if [ "${#identity}" != 40 ]; then
  echo "Expected a 40-character macOS signing certificate fingerprint." >&2
  exit 1
fi

if ! has_identity "$identity"; then
  echo "Missing $name signing identity $identity. Import the certificate and its private key into Keychain." >&2
  exit 1
fi

/usr/bin/codesign --force --sign "$identity" --identifier "$identifier" "$target"
/usr/bin/codesign --verify --strict -R="$requirement and certificate leaf = H\"$identity\"" "$target"
