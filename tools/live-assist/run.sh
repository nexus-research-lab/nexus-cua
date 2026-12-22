#!/bin/sh
# Launch only the chart lab and an isolated local sidecar. No global input.
set -eu
cd "$(dirname "$0")/../.."
case ${1:-} in
    ""|--frame-test|--self-test|--build|--check) ;;
    *) echo "usage: $0 [--build | --check | --frame-test | --self-test]" >&2; exit 2 ;;
esac
[ "$(uname -s)" = Darwin ] || { echo "macOS required" >&2; exit 2; }
app="$PWD/target/live-assist/Nexus Chart Lab.app"
if [ "${1:-}" = --frame-test ]; then
    app="$PWD/target/live-frame/Nexus Chart Lab.app"
fi
bin="$app/Contents/MacOS"
src=tools/live-assist/macos
arch="$(uname -m)-apple-macos14"
if [ "${1:-}" = --check ]; then
    checks=$(mktemp -d /tmp/nexus-chart-check.XXXXXXXX)
    trap 'rm -rf "$checks"' EXIT
    swiftc -swift-version 5 -parse-as-library -target "$arch" -typecheck "$src"/*.swift
    swiftc -swift-version 5 -parse-as-library -target "$arch" -o "$checks/offline" \
        "$src/Requests.swift" "$src/Messages.swift" "$src/Chart.swift" tools/live-assist/checks/Offline.swift
    "$checks/offline"
    swiftc -swift-version 5 -parse-as-library -target "$arch" -typecheck \
        "$src/Chart.swift" tools/live-assist/checks/Frame.swift
    swiftc -swift-version 5 -parse-as-library -target "$arch" -o "$checks/fixture" \
        "$src/Requests.swift" "$src/Messages.swift" "$src/Chart.swift" "$src/Voice.swift" \
        "$src/Assistant.swift" "$src/Scenario.swift" tools/live-assist/checks/AppKit.swift
    (cd sdk/go && NEXUS_CUA_CHART_CHECK="$checks/fixture" \
        go test ./examples/live-chart -run '^TestAppKitChart$' -v -count=1)
    exit 0
fi
if [ "${1:-}" != --build ]; then
    # Diagnostic only. Window visibility and authorization are validated
    # separately for every preview and action.
    swift -e 'import CoreGraphics
    if (CGSessionCopyCurrentDictionary() as? [String:Any])?["CGSSessionScreenIsLocked"] as? Bool == true {
        print("The desktop is locked. Unlock to run the chart lab or use --check for offline tests.")
        exit(1)
    }'
fi
mkdir -p "$bin"
cargo build --locked --package nexus-cua --bin nexuscua
if [ "${1:-}" = --frame-test ]; then
    (cd sdk/go && go list -f '{{context.ReleaseTags}}' . | grep -q 'go1.24') || {
        echo "Go 1.24+ required for confined artifact reads" >&2; exit 2;
    }
    (cd sdk/go && go test -c -o "$bin/live-chart-helper" ./examples/live-chart)
    swiftc -swift-version 5 -parse-as-library -target "$arch" \
        -o "$bin/NexusLiveChart" "$src/Chart.swift" tools/live-assist/checks/Frame.swift
else
    (cd sdk/go && go build -o "$bin/live-chart-helper" ./examples/live-chart)
    swiftc -swift-version 5 -parse-as-library -target "$arch" \
        -o "$bin/NexusLiveChart" "$src"/*.swift
fi
cp "$src/Info.plist" "$app/Contents/Info.plist"
codesign --force --sign - --timestamp=none "$bin/live-chart-helper"
codesign --force --sign - --timestamp=none "$app"
if [ "${1:-}" = --build ]; then printf '%s\n' "$app"; exit 0; fi

private=$(mktemp -d /private/tmp/nexus-chart.XXXXXXXX)
cleanup() {
    if [ -n "${chart_pid:-}" ]; then
        kill -TERM "$chart_pid" 2>/dev/null || :
        wait "$chart_pid" 2>/dev/null || :
    fi
    if [ -n "${sidecar_pid:-}" ]; then
        kill -INT "$sidecar_pid" 2>/dev/null || :
        wait "$sidecar_pid" 2>/dev/null || :
    fi
    rm -rf "$private"
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP
target/debug/nexuscua --log-level error serve --dev-root "$private" \
    --max-frame-bytes 4194304 > /dev/null 2>&1 &
sidecar_pid=$!
export NEXUS_CUA_LIVE_ENDPOINT="$private/service.sock"
export NEXUS_CUA_LIVE_TOKEN_FILE="$private/token"
i=0
while [ ! -S "$NEXUS_CUA_LIVE_ENDPOINT" ]; do
    kill -0 "$sidecar_pid" 2>/dev/null || { echo "sidecar failed to start" >&2; exit 1; }
    i=$((i+1))
    [ "$i" -lt 100 ] || { echo "sidecar startup timeout" >&2; exit 1; }
    sleep 0.05
done
if [ "${1:-}" = --frame-test ]; then
    NEXUS_CUA_FRAME_CHECK=1 "$bin/live-chart-helper" -test.run '^TestChartRegions$' -test.v
    exit 0
fi
"$bin/NexusLiveChart" "$@" &
chart_pid=$!
result=0
wait "$chart_pid" || result=$?
chart_pid=
exit "$result"
