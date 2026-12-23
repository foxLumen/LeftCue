#!/bin/sh
# Build a private reader into the dashboard. No scripts, hostnames or
# executable paths are accepted from the HTTP client at runtime.
set -eu
cd "$(dirname "$0")/.."
out=web/dist/billing
if [ "${1:-}" != test ]; then
  rm -f "$out/WalletAuth" "$out/Reader" "$out/Info.plist"
fi
[ "$(uname -s)" = Darwin ] && [ "$(go env GOOS)" = darwin ] || exit 0
case "$(go env GOARCH)" in
  arm64) arch=arm64 ;;
  amd64) arch=x86_64 ;;
  *) exit 0 ;;
esac
temp="$(mktemp -d)"
trap 'rm -rf "$temp"' EXIT
cp native/Billing.swift "$temp/main.swift"
if [ "${1:-}" = test ]; then
  xcrun swiftc -D TESTING -target "$(uname -m)-apple-macosx14.0" -framework AppKit \
    native/WalletAuth.swift -o "$temp/WalletAuth"
  "$temp/WalletAuth"
  echo "Wallet input offline fixture passed"
  # Serialize the same JS as the reader. This variant has no external
  # navigation or persistent site store, only an offline weekly meter.
  node web/browser/plans.js > "$temp/plans.json"
  node -e '
    const plan = JSON.parse(require("node:fs").readFileSync(process.argv[1])).grok;
    console.log("let usageScript = " + JSON.stringify(plan.steps[3].script));
    console.log("let weeklyScript = " + JSON.stringify(plan.steps[1].weekly));
    console.log("let mergeScript = " + JSON.stringify(plan.combine));
  ' "$temp/plans.json" > "$temp/fixtureScripts.swift"
  xcrun swiftc -D TESTING -target "$(uname -m)-apple-macosx14.0" -framework AppKit -framework WebKit \
    "$temp/main.swift" native/WebsiteStore.swift "$temp/fixtureScripts.swift" -o "$temp/fixture"
  [ "$("$temp/fixture")" = '{"ok":true}' ]
  echo "WebKit offline fixture passed"
  # Launch from different private app paths, just like web.ReadBilling.
  bundle="local.leftcue.billing.fixture"
  cat > "$temp/stores.swift" <<EOF
import Foundation
let testBundle = "$bundle"
let firstStore = UUID(uuidString: "$(uuidgen)")!
let otherStore = UUID(uuidString: "$(uuidgen)")!
EOF
  cp native/tests/WebsiteStore.swift "$temp/main.swift"
  xcrun swiftc -target "$(uname -m)-apple-macosx14.0" -framework AppKit -framework WebKit \
    "$temp/main.swift" "$temp/stores.swift" native/WebsiteStore.swift -o "$temp/Reader"
  fixture_app() {
    contents="$temp/$1.app/Contents"
    mkdir -p "$contents/MacOS" || return 1
    sed "s/local.leftcue.billing/$bundle/" native/Info.plist > "$contents/Info.plist" || return 1
    cp "$temp/Reader" "$contents/MacOS/Reader" || return 1
    echo "Testing WebKit storage: $1"
    "$contents/MacOS/Reader" "$1"
  }
  status=0
  fixture_app write && fixture_app read && fixture_app isolated || status=1
  fixture_app cleanup && fixture_app cleared || status=1
  fixture_app cleanup
  [ "$status" = 0 ]
  echo "WebKit cross-process storage and site isolation passed"
  exit 0
fi
mkdir -p "$out"
node web/browser/plans.js > "$temp/plans.json"
node -e '
  const f = require("node:fs").readFileSync(process.argv[1]);
  const data = JSON.parse(f);
  if (Object.keys(data).length !== 6) throw Error("missing site plan");
  console.log("import Foundation\nlet bundledPlans = Data(base64Encoded: \"" + f.toString("base64") + "\")!");
' "$temp/plans.json" > "$temp/plans.swift"
xcrun swiftc -O -target "$arch-apple-macosx14.0" -framework AppKit -framework WebKit \
  "$temp/main.swift" "$temp/plans.swift" native/WebsiteStore.swift -o "$temp/Reader"
xcrun swiftc -O -target "$arch-apple-macosx14.0" -framework AppKit \
  native/WalletAuth.swift -o "$temp/WalletAuth"
cp "$temp/WalletAuth" "$out/WalletAuth"
cp "$temp/Reader" "$out/Reader"
cp native/Info.plist "$out/Info.plist"
