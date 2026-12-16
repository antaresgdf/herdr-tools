// Generated from shared/bootstrap.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// The install of a herdr-tools release on this computer: the mods run it
// when the CLIs are missing or offer another API (env.js), and make install
// runs it for a dist folder (tools/bootstrap.mjs). It needs sh, tar, curl or
// wget for a URL, and shasum or sha256sum: all there on macOS and Linux.
// No "herdr" import here: node tests load this file.
//
//   sh -c INSTALL herdr-tools-install SOURCE SUMS_SHA256 [VERSION]
//
// SOURCE is a dist folder or an https URL with the release's files.
// SHA256SUMS there must have the SHA-256 SUMS_SHA256: the mods carry it
// (release.js), so they install exactly the release whose files they name.
// The archive for this computer must match SHA256SUMS; it is unpacked and
// its herdr-tools install puts it in place. With VERSION, nothing happens
// when that release is the one in use, with all its CLIs. One install runs at
// a time: several mods start at once and all find the CLIs missing.
// String.raw keeps the script as written; it has no "$" + "{" for that reason.
export const INSTALL = String.raw`set -eu
say() { printf 'herdr-tools: %s\n' "$*" >&2; }
die() { say "$*"; exit 1; }
src=$1 sums=$2 version=$3
[ -n "$sums" ] || die "give the SHA-256 of SHA256SUMS"
case "$src" in
  https://*) ;;
  http://*) die "refusing plain http: give an https URL or a folder" ;;
  *) [ -d "$src" ] || die "$src is not a folder"; src=$(cd "$src" && pwd -P) ;;
esac
src=$(printf '%s' "$src" | sed 's|/*$||')
case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) die "$(uname -s) is not supported" ;;
esac
case "$(uname -m)" in
  arm64 | aarch64) arch=arm64 ;;
  x86_64 | amd64) arch=amd64 ;;
  *) die "$(uname -m) is not supported" ;;
esac
data=$(printenv XDG_DATA_HOME || true)
[ -n "$data" ] || data=$HOME/.local/share
data=$data/herdr-tools
mkdir -p "$data/staging"
lock="$data/staging/install.lock"
waited=0
until mkdir "$lock" 2>/dev/null; do
  [ "$waited" -lt 900 ] || die "another install has held $lock for 15 minutes: remove that folder if none runs"
  sleep 1
  waited=$((waited + 1))
done
work=
trap 'rm -rf "$work"; rmdir "$lock"' EXIT
trap 'exit 1' INT TERM
work=$(mktemp -d "$data/staging/install-XXXXXX")
whole() { for c in ws herdr-agents herdr-bots herdr-tools rg; do [ -x "$data/current/bin/$c" ] || return 1; done; }
if [ -n "$version" ] && whole && grep -q "\"version\": \"$version\"" "$data/current/release.json" 2>/dev/null; then
  say "herdr-tools $version is installed"
  exit 0
fi
fetch() {
  case "$src" in
    https://*)
      if command -v curl >/dev/null 2>&1; then
        curl -fsSL --proto '=https' --tlsv1.2 -o "$work/$1" "$src/$1" || die "cannot download $src/$1"
      elif command -v wget >/dev/null 2>&1; then
        wget -q -O "$work/$1" "$src/$1" || die "cannot download $src/$1"
      else
        die "downloading needs curl or wget"
      fi ;;
    *) cp "$src/$1" "$work/$1" || die "$src has no $1" ;;
  esac
}
sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  else shasum -a 256 "$1" | cut -d' ' -f1
  fi
}
fetch SHA256SUMS
got=$(sha256 "$work/SHA256SUMS")
[ "$got" = "$sums" ] || die "SHA256SUMS of $src has SHA-256 $got, these mods expect $sums"
suffix="-$os-$arch.tar.gz"
name=$(awk -v s="$suffix" '{ n = $2; sub(/^\*/, "", n)
  if (n ~ /^herdr-tools-[0-9]/ && substr(n, length(n) - length(s) + 1) == s) print n }' "$work/SHA256SUMS")
[ -n "$name" ] || die "no herdr-tools archive for $os/$arch in $src"
[ "$(printf '%s\n' "$name" | wc -l | tr -d ' ')" = 1 ] || die "several herdr-tools archives for $os/$arch in $src"
want=$(awk -v n="$name" '{ m = $2; sub(/^\*/, "", m); if (m == n) print $1 }' "$work/SHA256SUMS")
fetch "$name"
got=$(sha256 "$work/$name")
[ "$got" = "$want" ] || die "$name: SHA-256 is $got, SHA256SUMS says $want"
tar -xzf "$work/$name" -C "$work"
top=$(basename "$name" .tar.gz)
cp "$work/SHA256SUMS" "$work/$top/SHA256SUMS"
"$work/$top/bin/herdr-tools" install -from "$work/$top" -source "$src"`;

/** The arguments after the script's name that install release ({version, url, sums}). */
export const installArgs = (release) => [release.url, release.sums, release.version];
