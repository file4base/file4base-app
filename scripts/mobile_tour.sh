#!/usr/bin/env bash
# Runs the File4Base Mobile tour (client/integration_test/mobile_tour_test.dart)
# on an iOS simulator or an Android emulator and saves a screenshot each time
# the tour asks for one.
#
#   scripts/mobile_tour.sh <device-id> <out-dir> \
#     F4B_SERVER=http://127.0.0.1:8090 F4B_DATABASE=... F4B_USER=... \
#     F4B_PASSWORD=... F4B_LAYOUTS=Customers,Orders
#
# <device-id> is an iOS simulator UDID (xcrun simctl list) or an Android
# serial (adb devices). An Android emulator reaches the host as 10.0.2.2.
set -euo pipefail
device="$1"; out="$2"; shift 2
mkdir -p "$out"
defines=()
for kv in "$@"; do defines+=("--dart-define=$kv"); done

snap() {
  if [[ "$device" == emulator-* || "$device" == *:* ]]; then
    adb -s "$device" exec-out screencap -p > "$out/$1.png"
  else
    xcrun simctl io "$device" screenshot "$out/$1.png" >/dev/null
  fi
  echo "saved $out/$1.png"
}

cd "$(dirname "$0")/../client"
flutter test integration_test/mobile_tour_test.dart -d "$device" "${defines[@]}" 2>&1 |
  while IFS= read -r line; do
    echo "$line"
    if [[ "$line" =~ F4B_SHOT\ ([A-Za-z0-9_.-]+) ]]; then snap "${BASH_REMATCH[1]}"; fi
  done
