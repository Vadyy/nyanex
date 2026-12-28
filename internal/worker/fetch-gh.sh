set -eu
version=$1
archive="gh_${version}_linux_amd64"
cd "$2"
curl --proto '=https' --proto-redir '=https' --fail --silent --show-error --location --retry 2 \
  "https://github.com/cli/cli/releases/download/v${version}/${archive}.tar.gz" -o gh.tar.gz
printf '%s  gh.tar.gz\n' "$3" | sha256sum --check --status
tar -xzOf gh.tar.gz "$archive/bin/gh" > gh
chmod 0755 gh
