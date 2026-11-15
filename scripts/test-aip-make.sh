#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
fixture="$(mktemp -d "${TMPDIR:-/tmp}/aip-make-test.XXXXXX")"
trap 'rm -rf -- "$fixture"' EXIT
mkdir -p "$fixture/tools" "$fixture/desktop"
cp "$root/Makefile" "$fixture/Makefile"
export AIP_MAKE_LOG="$fixture/commands"
cat > "$fixture/tools/go" <<'GO'
#!/usr/bin/env bash
set -euo pipefail
if [[ "$*" == "env GOEXE" ]]; then printf '.exe\n'; exit 0; fi
printf '%s|%s|%s\n' "${GOOS:-host}/${GOARCH:-host}" "$PWD" "$*" >> "$AIP_MAKE_LOG"
if [[ "${AIP_FAIL_PLATFORM:-}" == "${GOOS:-host}" ]]; then exit 43; fi
if [[ "$1" == build ]]; then
  while [[ "$1" != -o ]]; do shift; done
  mkdir -p "$(dirname "$2")"
  printf '%s\n' "${@: -1}" > "$2"
fi
GO
chmod +x "$fixture/tools/go"
export PATH="$fixture/tools:$PATH"
cd "$fixture"

make VERSION=make-test
[[ "$(cat bin/aip.exe)" == ./cmd/aip ]]
[[ "$(find bin -type f | wc -l)" -eq 1 ]]
make plugin-example VERSION=make-test
[[ "$(cat bin/reasonix-plugin-example.exe)" == ./cmd/reasonix-plugin-example ]]

make cross VERSION=make-test
for platform in darwin-amd64 darwin-arm64 linux-amd64 linux-arm64 windows-amd64 windows-arm64; do
  suffix=; [[ "$platform" != windows-* ]] || suffix=.exe
  [[ "$(cat "dist/aip-$platform$suffix")" == ./cmd/aip ]]
done
[[ "$(find dist -type f | wc -l)" -eq 6 ]]

: > "$AIP_MAKE_LOG"
if AIP_FAIL_PLATFORM=linux make cross VERSION=make-test; then
  echo 'cross build hid a compiler failure' >&2; exit 1
fi
[[ "$(wc -l < "$AIP_MAKE_LOG")" -eq 3 ]]

: > "$AIP_MAKE_LOG"
make desktop-test desktop-test-short
grep -Fq "$fixture/desktop|test . ./cmd/aip-desktop" "$AIP_MAKE_LOG"
grep -Fq "$fixture/desktop|test -short . ./cmd/aip-desktop" "$AIP_MAKE_LOG"
echo 'AIP Make entry routing and failure propagation passed (mock compiler)'
