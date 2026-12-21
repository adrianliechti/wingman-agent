#!/bin/sh
set -eu

# appbundle generates the Info.plist and ad-hoc signature. Restore the
# signature after adding the usage description it doesn't yet support.
bundle=${1:?missing app bundle path}
plutil -replace NSScreenCaptureUsageDescription -string \
  "Computer Use shares screenshots of the window or display you select with the model in this chat." \
  "$bundle/Contents/Info.plist"
codesign --force --sign - "$bundle"
codesign --verify --strict "$bundle"
