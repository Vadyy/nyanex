#!/bin/sh
# Text clipboard for the headless project session.
set -eu
: "${NYANEX_CLIPBOARD_DIR:?missing project clipboard}"
read_clip=false
while [ "$#" -gt 0 ]; do
  case "$1" in
    -selection|-sel) shift; [ "${1:-}" = clipboard ] || exit 2 ;;
    -o|-out) read_clip=true ;;
    -i|-in) ;;
    *) exit 2 ;;
  esac
  shift
done
cd "$NYANEX_CLIPBOARD_DIR"
if "$read_clip"; then
  cat text
else
  umask 077
  tmp=$(mktemp .copy-XXXXXXXX)
  trap 'rm -f "$tmp"' EXIT
  head -c 8193 > "$tmp"
  [ "$(wc -c < "$tmp")" -le 8192 ] || { echo 'Project clipboard limit is 8 KiB' >&2; exit 1; }
  mv -f "$tmp" text
fi
