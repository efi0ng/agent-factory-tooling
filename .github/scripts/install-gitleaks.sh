#!/bin/sh
# Installs gitleaks $GITLEAKS_VERSION into /usr/local/bin after checking the archive against the release's checksums.
# Downloads into $RUNNER_TEMP, never into the checkout: an untracked file there would make build info say "modified".
set -eu
cd "${RUNNER_TEMP:?}"
base="https://github.com/gitleaks/gitleaks/releases/download/v${GITLEAKS_VERSION:?}"
archive="gitleaks_${GITLEAKS_VERSION}_linux_x64.tar.gz"
curl -fsSL -O "$base/$archive" -O "$base/gitleaks_${GITLEAKS_VERSION}_checksums.txt"
grep " $archive\$" "gitleaks_${GITLEAKS_VERSION}_checksums.txt" | sha256sum --check -
sudo tar -xzf "$archive" -C /usr/local/bin gitleaks
gitleaks version
