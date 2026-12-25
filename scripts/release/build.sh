#!/usr/bin/env bash
# Builds the release archives. See docs/releasing.md.
# Usage: scripts/release/build.sh v0.1.0
set -euo pipefail

version=${1:?usage: build.sh <version, such as v0.1.0>}
if [[ ! $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "invalid version: $version" >&2
  exit 1
fi

cd "$(dirname "$0")/../.."
out=release
rm -rf "$out"
mkdir -p "$out"

# The text between this version's heading and the next one.
notes=$(awk -v heading="## [${version#v}]" '
  /^## \[/ || /^\[[^]]+\]: / { inside = index($0, heading) == 1; if (inside) print; next }
  inside { print }
' CHANGELOG.md)
if [[ -z $notes ]]; then
  echo "CHANGELOG.md has no section for ${version#v}" >&2
  exit 1
fi
if [[ ${notes%%$'\n'*} != *" - "[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]* ]]; then
  echo "the CHANGELOG.md section for ${version#v} has no release date" >&2
  exit 1
fi
printf '%s\n' "${notes#*$'\n'}" > "$out/notes.md"

for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  os=${target%/*}
  arch=${target#*/}
  suffix=
  if [[ $os == windows ]]; then suffix=.exe; fi

  name=tryout_${version#v}_${os}_${arch}
  mkdir -p "$out/$name/configs"
  for command in reverse-proxy admin-api; do
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
      -ldflags "-s -w -X github.com/ktrubilo9/tryout/internal/version.Version=$version" \
      -o "$out/$name/$command$suffix" "./cmd/$command"
  done
  cp LICENSE README.md CHANGELOG.md "$out/$name/"
  cp -r configs/examples "$out/$name/configs/"

  tar -C "$out" -czf "$out/$name.tar.gz" "$name"
  rm -r "${out:?}/$name"
  echo "built $name.tar.gz"
done

(cd "$out" && sha256sum -- *.tar.gz > SHA256SUMS)
