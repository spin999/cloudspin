#!/usr/bin/env bash
set -euo pipefail

cases=$1
infra="$(cd "$(dirname "$0")/../infra" && pwd)"
fn=$(tofu -chdir="$infra" output -raw function_name)
arn=$(tofu -chdir="$infra" output -raw kvs_arn)
live=$(aws cloudfront-keyvaluestore get-key --kvs-arn "$arn" --key live_release --query Value --output text 2>/dev/null || echo none)
etag=$(aws cloudfront describe-function --name "$fn" --stage DEVELOPMENT --query ETag --output text)
event=$(mktemp)
trap 'rm -f "$event"' EXIT

failed=0
while IFS=$'\t' read -r uri expected; do
  expected=${expected//\{live\}/$live}
  jq -n --arg uri "$uri" '{version: "1.0", context: {eventType: "viewer-request"}, viewer: {ip: "192.0.2.1"},
    request: {method: "GET", uri: $uri, headers: {}, cookies: {}, querystring: {}}}' > "$event"
  output=$(aws cloudfront test-function --name "$fn" --if-match "$etag" --stage DEVELOPMENT \
    --event-object "fileb://$event" --query TestResult.FunctionOutput --output text)
  actual=$(jq -r '.request.uri // (.response.statusCode | tostring)' <<< "$output")
  if [[ $actual == "$expected" ]]; then
    echo "PASS $uri $actual"
  else
    echo "FAIL $uri $actual (expected $expected)"
    failed=1
  fi
done < "$cases"
exit $failed
