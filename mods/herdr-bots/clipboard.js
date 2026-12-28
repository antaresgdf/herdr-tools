import { appHome, exec, window } from "herdr";

// Only image data, never a file URL or a path from the clipboard.
const mac = `ObjC.import("AppKit");
function run() {
  const board = $.NSPasteboard.generalPasteboard;
  const types = ObjC.deepUnwrap(board.types) || [];
  const type = ["public.png", "public.jpeg", "com.compuserve.gif", "org.webmproject.webp", "public.tiff", "com.microsoft.bmp"]
    .find(t => types.includes(t));
  if (!type) return;
  let data = board.dataForType(type);
  if (type === "public.tiff" || type === "com.microsoft.bmp") {
    data = $.NSBitmapImageRep.imageRepWithData(data).representationUsingTypeProperties($.NSBitmapImageFileTypePNG, $({}));
  }
  $.NSFileHandle.fileHandleWithStandardOutput.writeData(data);
}`;

const linux = `if [ -n "$WAYLAND_DISPLAY" ]; then
  command -v wl-paste >/dev/null || fail "Install wl-clipboard to paste images on Wayland."
  types=$(wl-paste --list-types) || return 1
  set -- wl-paste --no-newline --type
else
  command -v xclip >/dev/null || fail "Install xclip to paste images on X11."
  types=$(xclip -selection clipboard -o -t TARGETS) || return 1
  set -- xclip -selection clipboard -o -t
fi
for mime in image/png image/jpeg image/gif image/webp; do
  if printf '%s\\n' "$types" | grep -Fxq "$mime"; then
    "$@" "$mime"
    return
  fi
done`;

// exec returns text. Keep the bytes on disk and give image() an app-relative name.
const capture = `set -e
umask 077
fail() { echo "$1" >&2; exit 1; }
read_image() {
  if [ "$1" = file ]; then
    [ -f "$2" ] && [ ! -L "$2" ] || exit 1
    cat "$2"
    return
  fi
  if [ "$1" = macos ]; then
    /usr/bin/osascript -l JavaScript -e "$2"
    return
  fi
  ${linux}
}
mkdir -p "$1"
cd "$1"
tmp=$(mktemp image-XXXXXXXX)
trap 'rm -f "$tmp"' EXIT
# Report a complete read separately from the bytes, even in shells without pipefail.
ok=$(
  exec 3>&1
  { read_image "$2" "$3" && echo ok >&3; } | head -c 52428801 > "$tmp"
)
[ "$(wc -c < "$tmp")" -le 52428800 ] || fail "The clipboard image exceeds 50 MiB."
[ "$ok" = ok ] || exit 1
[ -s "$tmp" ] || fail "No supported image on the clipboard."
case $(od -An -N12 -tx1 "$tmp" | tr -d '[:space:]') in
  89504e470d0a1a0a*) ext=png ;;
  ffd8ff*) ext=jpg ;;
  474946383[79]61*) ext=gif ;;
  52494646????????57454250) ext=webp ;;
  *) fail "Invalid clipboard image." ;;
esac
mv "$tmp" "$tmp.$ext"
echo "$tmp.$ext"`;

async function stage(source, value) {
  const file = source === "file";
  const folder = "data/herdr-bots/" + (file ? "previews" : "clipboard"), dir = appHome() + "/" + folder;
  const r = await exec("sh", ["-c", capture, file ? "preview-image" : "paste-image", dir, source, value], { timeout: 10000 });
  if (file && r.code) return null;
  if (r.code) throw new Error(r.stderr.trim() || "Could not read the clipboard image.");
  const name = r.stdout.trim();
  return { path: dir + "/" + name, preview: folder + "/" + name };
}

export const pasteImage = () => stage(window().platform, mac);
export const previewImage = path => stage("file", path);
