#!/usr/bin/env bash
set -euo pipefail

release=$1
infra="$(cd "$(dirname "$0")/../infra" && pwd)"
url=$(tofu -chdir="$infra" output -raw url)
start=$(date +%s)
streak=0

while (( $(date +%s) - start < 300 )); do
  served=$(curl -sI "$url/" | tr -d '\r' | awk -F': ' 'tolower($1) == "x-amz-meta-getspin-release" { print $2 }')
  if [[ $served == "$release" ]]; then
    (( streak == 0 )) && first=$(date +%s)
    streak=$((streak + 1))
    if (( streak == 5 )); then
      echo "live after $(( first - start ))s"
      exit 0
    fi
  else
    streak=0
  fi
  sleep 1
done
echo "$release not live after 300s" >&2
exit 1
