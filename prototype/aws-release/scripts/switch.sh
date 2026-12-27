#!/usr/bin/env bash
set -euo pipefail

release=$1
expected=$2
infra="$(cd "$(dirname "$0")/../infra" && pwd)"
arn=$(tofu -chdir="$infra" output -raw kvs_arn)

if [[ ! $release =~ ^rel_[A-Za-z0-9]{6,64}$ ]]; then
  echo "invalid release id: $release" >&2
  exit 2
fi

etag=$(aws cloudfront-keyvaluestore describe-key-value-store --kvs-arn "$arn" --query ETag --output text)
if ! current=$(aws cloudfront-keyvaluestore get-key --kvs-arn "$arn" --key live_release --query Value --output text 2>&1); then
  if [[ $current != *ResourceNotFoundException* ]]; then
    echo "$current" >&2
    exit 9
  fi
  current=none
fi

if [[ $current != "$expected" ]]; then
  echo "live release is $current, expected $expected" >&2
  exit 9
fi

if ! err=$(aws cloudfront-keyvaluestore put-key --kvs-arn "$arn" --key live_release --value "$release" --if-match "$etag" --output text 2>&1); then
  echo "$err" >&2
  exit 9
fi
echo "live_release set to $release"
