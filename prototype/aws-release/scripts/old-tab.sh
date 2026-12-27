#!/usr/bin/env bash
set -euo pipefail

from=$1
to=$2
here="$(cd "$(dirname "$0")" && pwd)"
infra="$here/../infra"
url=$(tofu -chdir="$infra" output -raw url)
arn=$(tofu -chdir="$infra" output -raw kvs_arn)

live() { aws cloudfront-keyvaluestore get-key --kvs-arn "$arn" --key live_release --query Value --output text; }

"$here/switch.sh" "$from" "$(live)" > /dev/null
"$here/watch.sh" "$from" > /dev/null
assets=$(curl -s "$url/" | grep -oE '(src|href)="/assets/[^"]+"' | sed -E 's/^(src|href)="(.*)"$/\2/')

"$here/switch.sh" "$to" "$from" > /dev/null
"$here/watch.sh" "$to" > /dev/null

failed=0
for path in $assets; do
  code=$(curl -s -o /dev/null -w '%{http_code}' "$url$path")
  echo "$code $path"
  [[ $code == 200 ]] || failed=1
done
[[ -n $assets ]] || failed=1
exit $failed
