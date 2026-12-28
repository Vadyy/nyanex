set -euo pipefail
umask 077
self=$1
echo "Preparing the local ${NYANEX_AGENT:-codex} worker."
if [[ ! -c /dev/kvm ]]; then
  echo 'Hardware virtualization is unavailable. Enable KVM on the receiver before starting a project.' >&2
  exit 1
fi
if [[ ! -r /dev/kvm || ! -w /dev/kvm ]]; then
  echo 'This login needs read/write access to /dev/kvm. Check membership in the kvm group and sign in again.' >&2
  exit 1
fi
missing=()
for tool in qemu-system-x86_64 qemu-img xorriso curl gpg; do
  command -v "$tool" >/dev/null || missing+=("$tool")
done
if (( ${#missing[@]} )); then
  echo "Installing receiver dependencies for: ${missing[*]}"
  if command -v pacman >/dev/null; then
    sudo pacman -S --needed qemu-base qemu-img libisoburn curl gnupg
  elif command -v apt-get >/dev/null; then
    sudo apt-get install qemu-system-x86 qemu-utils xorriso curl gnupg
  else
    echo 'Automatic package installation supports pacman and apt. Missing tools are listed above.' >&2
    exit 1
  fi
fi
[[ ${NYANEX_AGENT:-codex} != claude ]] || command -v claude >/dev/null || { echo 'Install Claude Code on the receiver first.' >&2; exit 1; }
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
cd "$work"
export GNUPGHOME="$work/keyring"
mkdir -m 700 "$GNUPGHOME"
base=https://cloud-images.ubuntu.com/noble/current
image=noble-server-cloudimg-amd64.img
key=D2EB44626FDDC30B513D5BB71A5D6C4C7DB87C81
fetch() { curl --proto '=https' --proto-redir '=https' --fail --location --retry 2 --show-error --output "$2" "$1"; }
echo 'Checking the Ubuntu image signature…'
fetch "https://keyserver.ubuntu.com/pks/lookup?op=get&search=0x$key" signer.asc
gpg --batch --import signer.asc
fetch "$base/SHA256SUMS" SHA256SUMS
fetch "$base/SHA256SUMS.gpg" SHA256SUMS.gpg
gpg --batch --status-fd 1 --verify SHA256SUMS.gpg SHA256SUMS >signature
awk -v k="$key" '$2=="VALIDSIG" && ($3==k || $NF==k){ok=1} END{exit !ok}' signature
awk -v n="$image" '$2==n || $2=="*"n{print;found++} END{exit found!=1}' SHA256SUMS >selected.sum
echo 'Downloading the shared worker image…'
fetch "$base/$image" "$image"
sha256sum --check selected.sum
"$self" prepare "$work/$image"
