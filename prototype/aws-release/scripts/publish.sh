#!/usr/bin/env bash
set -euo pipefail

dir=$1
release=$2
infra="$(cd "$(dirname "$0")/../infra" && pwd)"
bucket=$(tofu -chdir="$infra" output -raw bucket)
manifest="$dir/manifest.json"
long_cache='public, max-age=31536000, immutable'

if [[ ! $release =~ ^rel_[A-Za-z0-9]{6,64}$ ]]; then
  echo "invalid release id: $release" >&2
  exit 2
fi
if ! files=$(jq -er '.files[] | [.path, .sha256, .contentType, (.immutable | tostring)] | @tsv' "$manifest"); then
  echo "cannot read the files of $manifest" >&2
  exit 2
fi

b64() { xxd -r -p <<< "$1" | base64; }

create() {
  local key=$1 file=$2 sum=$3 type=$4 cache=$5
  shift 5
  local err existing
  if ! err=$(aws s3api put-object --bucket "$bucket" --key "$key" --body "$file" \
    --checksum-algorithm SHA256 --checksum-sha256 "$sum" --content-type "$type" --cache-control "$cache" \
    --if-none-match '*' "$@" --output text 2>&1 > /dev/null); then
    if [[ $err != *PreconditionFailed* ]]; then
      echo "$err" >&2
      exit 8
    fi
    existing=$(aws s3api head-object --bucket "$bucket" --key "$key" --checksum-mode ENABLED --query ChecksumSHA256 --output text)
    if [[ $existing != "$sum" ]]; then
      echo "$key already exists with different content" >&2
      exit 8
    fi
  fi
}

verify() {
  local key=$1 sum=$2 type=$3 cache=$4
  local actual
  actual=$(aws s3api head-object --bucket "$bucket" --key "$key" --checksum-mode ENABLED \
    --query '[ChecksumSHA256, ContentType, CacheControl]' --output text)
  if [[ $actual != "$sum"$'\t'"$type"$'\t'"$cache" ]]; then
    echo "verification failed for $key: $actual" >&2
    exit 8
  fi
}

shared=()
own=()
while IFS=$'\t' read -r path sha type immutable; do
  if [[ ! $sha =~ ^[0-9a-f]{64}$ || -z $type || ! -f "$dir/dist/$path" ]]; then
    echo "invalid manifest entry: $path" >&2
    exit 2
  fi
  case $immutable in
    true) shared+=("$path"$'\t'"$sha"$'\t'"$type") ;;
    false) own+=("$path"$'\t'"$sha"$'\t'"$type") ;;
    *)
      echo "invalid manifest entry: $path has immutable=$immutable" >&2
      exit 2
      ;;
  esac
done <<< "$files"

for entry in "${shared[@]}"; do
  IFS=$'\t' read -r path sha type <<< "$entry"
  sum=$(b64 "$sha")
  create "shared/$path" "$dir/dist/$path" "$sum" "$type" "$long_cache"
  verify "shared/$path" "$sum" "$type" "$long_cache"
done
for entry in "${own[@]}"; do
  IFS=$'\t' read -r path sha type <<< "$entry"
  sum=$(b64 "$sha")
  create "releases/$release/$path" "$dir/dist/$path" "$sum" "$type" no-cache --metadata "getspin-release=$release"
  verify "releases/$release/$path" "$sum" "$type" no-cache
done

echo "verified $(( ${#shared[@]} + ${#own[@]} )) files"
