# AWS Release Switch and State Recovery Prototype Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Prove in a real AWS account that a release goes live and rolls back by changing one CloudFront KeyValueStore key, that old browser tabs keep loading their hashed files, and that a project whose local OpenTofu state is lost can be recovered from a backup without creating duplicates. These are the phase 0 exit criteria for Person B.

**Architecture:** OpenTofu creates a private S3 bucket, a CloudFront distribution with origin access control, a viewer-request CloudFront Function and a KeyValueStore. Shell scripts upload a `testdata/artifact`-shaped release, verify it against its manifest, and switch the `live_release` key with a conditional write. A small Go program checks that AWS SDK for Go v2 can make the same conditional write. Everything lives in `prototype/aws-release/`, outside `internal/`. The results go into `docs/aws-prototype.md` and decide the design of B3, B4 and B8.

**Tech Stack:** OpenTofu (Homebrew), the `hashicorp/aws` provider, CloudFront Functions runtime `cloudfront-js-2.0`, AWS CLI v2.32 or later (for `aws login`), `jq`, `curl`, Go 1.27 with AWS SDK for Go v2.

**Spec:** `getspin-product-scope-requirements.md`: §9.2 (protecting and moving state), §9.3 (lock and conditional write), §10.2 (OpenTofu), §11.1 to §11.6 (AWS static hosting), §17 phase 0.

## Global Constraints

- Nothing under `internal/`, `cmd/` or `testdata/` changes. The shared contracts S1 to S7 stay as they are.
- All code goes in `prototype/aws-release/`. The findings go in `docs/aws-prototype.md`.
- OpenTofu state lives outside the repository, at `~/.getspin-prototype/terraform.tfstate`, in a directory with mode `0700`.
- Every taggable resource is tagged `project=getspin-proto`, `environment=production`, `managed-by=getspin`, through the provider's `default_tags`.
- AWS access comes only from `aws login` into the named profile `getspin-dev`, with `export AWS_PROFILE=getspin-dev` in every shell. Never use the static keys in `~/.aws/credentials`. If a command fails because the session expired, run `aws login --profile getspin-dev` and repeat that step.
- The provider sets `allowed_account_ids = [var.account_id]`, so a wrong account stops before any change.
- The `live_release` key is written only by `switch.sh` and `kvsprobe`, never by OpenTofu. Switching releases must not show up as infrastructure drift (§10.2).
- A release directory `releases/<release-id>/` is written once and never modified (§11.2).
- Release IDs match `^rel_[A-Za-z0-9]{6,64}$`. The prototype uses `rel_proto0001`, `rel_proto0002` and `rel_proto0003`.
- Pin the AWS provider to the exact version that `tofu init` resolves, as `version = "= x.y.z"`, and commit `.terraform.lock.hcl`.
- No code comments, unless something can't be inferred from the code. In that case, one terse line.
- Commit only when the developer asks.
- Script exit codes follow getSpin's: `2` invalid input, `8` deployment failed, `9` the live release isn't what we expected.
- Destroy every resource at the end (Task 8).

## Review Focus

1. **Name collision in `shared/`.** A hashed file name that already exists in `shared/` with different content must stop the publish, not overwrite the file (Task 3, Step 4).
2. **A stale ETag.** A second write that uses the same ETag must fail and leave the pointer unchanged (Task 4, Step 5).
3. **The live release is not the expected one**, for example after another machine deployed. The switch must refuse before it writes anything (Task 4, Step 4).
4. **A missing file with an extension in `spa` mode** must return 404, not the entry page (Task 2 case list, then checked with curl in Task 4, Step 6).
5. **A tab opened on a newer release, then a rollback.** The newer release's hashed files must still load (Task 5, Step 3).

---

### Task 1: Infrastructure skeleton with a pass-through function

**Files:**
- Create: `prototype/aws-release/infra/main.tf`
- Create: `prototype/aws-release/infra/variables.tf`
- Create: `prototype/aws-release/infra/outputs.tf`
- Create: `prototype/aws-release/infra/function.js.tftpl`
- Create: `prototype/aws-release/infra/.terraform.lock.hcl` (generated)
- Modify: `.gitignore` (add `prototype/aws-release/infra/.terraform/`)

**Interfaces:**
- Produces OpenTofu outputs that every later task reads with `tofu -chdir=prototype/aws-release/infra output -raw <name>`:
  - `bucket`: the bucket name
  - `distribution_id`
  - `url`: `https://<distribution domain>`
  - `kvs_arn`
  - `function_name`
- Produces the variables:
  - `account_id` (string, required)
  - `region` (string, required)
  - `project` (string, default `"getspin-proto"`)
  - `routing` (string, default `"spa"`, validated to `spa` or `multi_page`)

- [ ] **Step 1: Install OpenTofu and sign in with `aws login`**

Run:
```bash
brew install opentofu && tofu version
aws login --profile getspin-dev
export AWS_PROFILE=getspin-dev
aws configure list
aws configure export-credentials --format process | jq '{temporary: has("SessionToken"), expires: .Expiration}'
aws sts get-caller-identity --query '[Account, Arn]' --output text
```
`aws login` opens a browser. Sign in as an IAM user with MFA, not as root. When the CLI asks for a region, answer `ap-south-1`.

Expected:
- an OpenTofu version
- `aws configure list` shows a credential type other than `shared-credentials-file`
- `temporary: true` and an expiry time a few hours ahead (the `jq` filter prints no secret)
- the 12-digit account ID that `getspin doctor` reported

- [ ] **Step 2: Write the infrastructure**

`main.tf` declares `required_providers { aws = { source = "hashicorp/aws" } }` and `backend "local" {}`. The state path is passed at init time.

The `aws` provider block sets `region`, `allowed_account_ids` and `default_tags` as described in Global Constraints.

Resources:

- **`aws_s3_bucket`**: named `"${var.project}-${var.account_id}"`, with `force_destroy = true`. Teardown only: the real `destroy` deletes releases explicitly.
- **`aws_s3_bucket_public_access_block`**: all four settings `true`.
- **`aws_s3_bucket_ownership_controls`**: `BucketOwnerEnforced`.
- **`aws_s3_bucket_server_side_encryption_configuration`**: `AES256`.
- **`aws_cloudfront_origin_access_control`**: type `s3`, signing `always`, `sigv4`.
- **`aws_s3_bucket_policy`**:
  - It allows principal service `cloudfront.amazonaws.com` to perform `s3:GetObject` on `<bucket>/*` and `s3:ListBucket` on `<bucket>`, with the condition `AWS:SourceArn` equal to the distribution ARN.
  - `ListBucket` makes a missing key return 404 instead of 403.
- **`aws_cloudfront_key_value_store`**: named `"${var.project}-live"`. Declare no keys.
- **`aws_cloudfront_function`**:
  - `runtime = "cloudfront-js-2.0"` and `publish = true`
  - `key_value_store_associations = [<kvs arn>]`
  - `code = templatefile("function.js.tftpl", { kvs_id = <kvs id>, routing = var.routing })`
- **`aws_cloudfront_distribution`**:
  - one S3 origin, using the bucket's regional domain name and the origin access control
  - `default_cache_behavior`:
    - `viewer_protocol_policy = "redirect-to-https"`
    - allowed and cached methods `GET` and `HEAD`
    - `compress = true`
    - `cache_policy_id = "658327ea-f89d-4fab-a63d-7e88639e58f6"` (managed CachingOptimized)
    - `response_headers_policy_id = "67f7725c-6f97-4210-82d7-5512b31e9d03"` (managed SecurityHeadersPolicy)
    - a `function_association` of type `viewer-request`
  - `price_class = "PriceClass_100"`
  - `http_version = "http2and3"`
  - `viewer_certificate { cloudfront_default_certificate = true }`
  - no geo restriction
  - no `default_root_object`, because the function routes `/`

`function.js.tftpl`, for this task only, is a `cloudfront-js-2.0` module with `async function handler(event) { return event.request; }`.

- [ ] **Step 3: Initialize and pin**

Run:
```bash
mkdir -p ~/.getspin-prototype && chmod 700 ~/.getspin-prototype
tofu -chdir=prototype/aws-release/infra init -backend-config="path=$HOME/.getspin-prototype/terraform.tfstate"
```
Then set the provider `version` to the exact version that init printed, and run init again.
Expected: `OpenTofu has been successfully initialized!` and a lock file listing exactly one `hashicorp/aws` version.

- [ ] **Step 4: Apply**

Run: `tofu -chdir=prototype/aws-release/infra apply -var account_id=<id> -var region=<region>`
Expected: apply completes and prints all five outputs. Write down how long the distribution took to create. It goes in the findings.

- [ ] **Step 5: Verify the bucket is private, and that a repeat run changes nothing**

Run:
```bash
aws s3api get-public-access-block --bucket "$(tofu -chdir=prototype/aws-release/infra output -raw bucket)"
curl -s -o /dev/null -w '%{http_code}\n' "https://<bucket>.s3.<region>.amazonaws.com/x"
tofu -chdir=prototype/aws-release/infra plan -var account_id=<id> -var region=<region> -detailed-exitcode
```
Expected:
- all four public access settings are `true`
- direct S3 access returns `403`
- `plan` exits `0` with `No changes.`

---

### Task 2: Routing function, tested in the CloudFront runtime

**Files:**
- Modify: `prototype/aws-release/infra/function.js.tftpl`
- Create: `prototype/aws-release/test/cases-spa.tsv`
- Create: `prototype/aws-release/test/cases-multi_page.tsv`
- Create: `prototype/aws-release/test/run.sh`

**Interfaces:**
- Consumes: the `function_name` and `kvs_arn` outputs from Task 1.
- Produces: `test/run.sh <cases-file>`.
  - It reads the live ID with `aws cloudfront-keyvaluestore get-key --kvs-arn <arn> --key live_release`.
  - It replaces `{live}` in each expected value with that ID.
  - It builds a viewer-request event for each case:
    ```json
    {"version":"1.0","context":{"eventType":"viewer-request"},"viewer":{"ip":"192.0.2.1"},"request":{"method":"GET","uri":"<uri>","headers":{},"cookies":{},"querystring":{}}}
    ```
  - It runs `aws cloudfront test-function --name <fn> --if-match <ETag from describe-function> --stage DEVELOPMENT --event-object fileb://<event>`.
  - It takes `.request.uri // (.response.statusCode|tostring)` from `TestResult.FunctionOutput`, prints `PASS|FAIL <uri> <actual>` per case, and exits `1` if any case fails.

- [ ] **Step 1: Write the case files (tab-separated `<request uri>` and `<expected uri or status>`)**

`cases-spa.tsv`:
```text
/	/releases/{live}/index.html
/index.html	/releases/{live}/index.html
/about	/releases/{live}/index.html
/about/team/	/releases/{live}/index.html
/robots.txt	/releases/{live}/robots.txt
/assets/index-3f9a1c2b.css	/shared/assets/index-3f9a1c2b.css
/assets/index-7b2e4d10.js	/shared/assets/index-7b2e4d10.js
/assets/logo-download.svg	/releases/{live}/assets/logo-download.svg
/assets/missing.js	/releases/{live}/assets/missing.js
```

`cases-multi_page.tsv`:
```text
/	/releases/{live}/index.html
/docs/	/releases/{live}/docs/index.html
/docs	/releases/{live}/docs/index.html
/docs/a.txt	/releases/{live}/docs/a.txt
/assets/index-3f9a1c2b.css	/shared/assets/index-3f9a1c2b.css
```

- [ ] **Step 2: Write `run.sh`, then run it against the pass-through function**

First set a test pointer. `PutKey` always needs the store's current ETag:
```bash
ARN=$(tofu -chdir=prototype/aws-release/infra output -raw kvs_arn)
aws cloudfront-keyvaluestore put-key --kvs-arn "$ARN" --key live_release --value rel_test000001 \
  --if-match "$(aws cloudfront-keyvaluestore describe-key-value-store --kvs-arn "$ARN" --query ETag --output text)"
prototype/aws-release/test/run.sh prototype/aws-release/test/cases-spa.tsv
```
Expected: FAIL on every case, because the uri comes back unchanged. Exit code `1`.

- [ ] **Step 3: Implement `handler(event)` in `function.js.tftpl`**

- Open the store with `import cf from 'cloudfront'` and `const kvs = cf.kvs('${kvs_id}')`.
- Read `live_release`. If the read throws, because the key is missing, return `{ statusCode: 503, statusDescription: 'Service Unavailable' }`.
- Routing:
  - **spa** (`${routing}` is `spa`): a uri that ends in `/`, or whose last segment has no `.`, becomes `/index.html`.
  - **multi_page**: a trailing `/` gets `index.html` appended. A last segment without `.` gets `/index.html` appended.
- Prefix:
  - A hashed file goes under `/shared`.
  - Everything else goes under `/releases/<live>`.
- A uri is hashed when it matches the Vite rule copied from `internal/artifact/files.go:33`, `^/assets/(?:.*[-.])?([A-Za-z0-9_-]{8})\.[a-z0-9]+$`, and the captured group does not match the `ordinary` rule from `files.go:43`, `^(?:[A-Z]?[a-z_-]+|[A-Z]+|)[0-9]*$`.

- [ ] **Step 4: Apply and run the spa cases**

Run: `tofu -chdir=prototype/aws-release/infra apply -var account_id=<id> -var region=<region>` then `prototype/aws-release/test/run.sh prototype/aws-release/test/cases-spa.tsv`
Expected: 9 PASS lines, exit `0`.

- [ ] **Step 5: Check multi_page routing, then go back to spa**

Run: apply with `-var routing=multi_page`, then `run.sh test/cases-multi_page.tsv`, then apply again without the variable.
Expected:
- 5 PASS lines
- the routing change shows up as a function update in the plan
- the final apply restores spa

- [ ] **Step 6: Check the missing-key response, then remove the test key**

Run:
```bash
aws cloudfront-keyvaluestore delete-key --kvs-arn "$ARN" --key live_release \
  --if-match "$(aws cloudfront-keyvaluestore describe-key-value-store --kvs-arn "$ARN" --query ETag --output text)"
printf '/\t503\n' > "$TMPDIR/none.tsv" && prototype/aws-release/test/run.sh "$TMPDIR/none.tsv"
```
Expected: `PASS / 503`. Then confirm that `tofu plan -detailed-exitcode` exits `0`, which shows that the key changes are not drift.

---

### Task 3: Publishing a release and verifying it against its manifest

**Files:**
- Create: `prototype/aws-release/scripts/publish.sh`
- Create: `prototype/aws-release/fixtures/release-b/manifest.json`
- Create: `prototype/aws-release/fixtures/release-b/dist/index.html`
- Create: `prototype/aws-release/fixtures/release-b/dist/robots.txt`
- Create: `prototype/aws-release/fixtures/release-b/dist/assets/index-5c8d1e3f.css`
- Create: `prototype/aws-release/fixtures/release-b/dist/assets/index-9a4b6c2e.js`

**Interfaces:**
- Consumes: the `bucket` output.
- Produces: `scripts/publish.sh <artifact-dir> <release-id>`.
  - `<artifact-dir>` holds `manifest.json` (contract S2) and `dist/`. The script reads only `files[]`.
  - Exit codes:
    - `0` with `verified <n> files`
    - `2` for a bad ID, or when `releases/<id>/` already has objects
    - `8` for a hashed-name collision or a failed verification

- [ ] **Step 1: Create release B**

Copy `testdata/artifact/dist`. Rename the two hashed files to `index-5c8d1e3f.css` and `index-9a4b6c2e.js`, change their contents, and point `index.html` at them. Change the `<title>` to `getSpin sample B`.

Write `manifest.json` in the S2 shape, with each `sha256` taken from `shasum -a 256`. `immutable` is `true` for the two assets only.

- [ ] **Step 2: Implement `publish.sh`**

1. Check the ID against the release ID pattern. If `aws s3api list-objects-v2 --prefix releases/<id>/ --max-keys 1` returns any key, exit `2`.
2. For each `immutable` file: `put-object` to `shared/<path>` with `--if-none-match '*'`, `--checksum-algorithm SHA256`, `--checksum-sha256 <base64 of the manifest hex, via xxd -r -p | base64>`, `--content-type` from the manifest and `--cache-control 'public, max-age=31536000, immutable'`.
   - If the put fails with `PreconditionFailed`, the object exists. Run `head-object --checksum-mode ENABLED` and exit `8` if its `ChecksumSHA256` differs.
3. For each other file: `put-object` to `releases/<id>/<path>` with the same checksum flags, `--cache-control no-cache` and `--metadata getspin-release=<id>`.
4. Run `head-object --checksum-mode ENABLED` on every key written or reused. Exit `8` unless `ChecksumSHA256`, `ContentType` and `CacheControl` all match.

Hashed files go first, so a collision stops the publish before any of the release's own files are written.

- [ ] **Step 3: Publish A and B, and refuse to publish A twice**

Run:
```bash
S=prototype/aws-release/scripts
$S/publish.sh testdata/artifact rel_proto0001
$S/publish.sh prototype/aws-release/fixtures/release-b rel_proto0002
$S/publish.sh testdata/artifact rel_proto0001; echo "exit=$?"
```
Expected: `verified 4 files` twice, then `exit=2`.

- [ ] **Step 4: A collision stops the publish (Review Focus 1)**

Run: copy `testdata/artifact` to `$TMPDIR/collide`. Change the bytes of `dist/assets/index-3f9a1c2b.css` and update its `sha256` in the copied manifest. Then run `$S/publish.sh $TMPDIR/collide rel_proto0003; echo "exit=$?"` and `aws s3api list-objects-v2 --bucket <bucket> --prefix releases/rel_proto0003/ --query 'KeyCount'`.
Expected: `exit=8`, and `0` keys under `releases/rel_proto0003/`.

---

### Task 4: Switching the live release with a conditional write, and timing it

**Files:**
- Create: `prototype/aws-release/scripts/switch.sh`
- Create: `prototype/aws-release/scripts/watch.sh`

**Interfaces:**
- Consumes: the `kvs_arn` and `url` outputs, and the releases published in Task 3.
- Produces: `scripts/switch.sh <release-id> <expected-current|none>`.
  - It reads the ETag with `describe-key-value-store` first, then `get-key live_release` (`none` when the key doesn't exist).
  - If the current value isn't the expected one, it exits `9` and prints `live release is <x>, expected <y>`. It writes nothing.
  - Otherwise it runs `put-key --if-match <that ETag>`. If the put fails, it exits `9`.
- Produces: `scripts/watch.sh <release-id>`.
  - Every second it runs `curl -sI <url>/` and reads `x-amz-meta-getspin-release`.
  - Once the header equals the ID on 5 checks in a row, it prints `live after <s>s`.
  - After 300 s it exits `1`.

- [ ] **Step 1: Implement both scripts.** Use `date +%s` for timing, since macOS `date` has no `%N`.

- [ ] **Step 2: First publish**

Run: `S=prototype/aws-release/scripts; $S/switch.sh rel_proto0001 none && $S/watch.sh rel_proto0001`
Expected: `live after <s>s`. The page body contains `getSpin sample`.

- [ ] **Step 3: Publish B, then roll back, and time each**

Run: `time ($S/switch.sh rel_proto0002 rel_proto0001 && $S/watch.sh rel_proto0002)` then `time ($S/switch.sh rel_proto0001 rel_proto0002 && $S/watch.sh rel_proto0001)`
Expected:
- both print `live after <s>s`
- the rollback's total `real` time is under 120 s (§14)
- no cache invalidation was issued

Repeat each switch 3 times and record the min, median and max for the findings.

- [ ] **Step 4: The wrong expected release is refused (Review Focus 3)**

Run: `$S/switch.sh rel_proto0002 rel_proto0002; echo "exit=$?"` while `rel_proto0001` is live.
Expected: `live release is rel_proto0001, expected rel_proto0002`, then `exit=9`. `get-key` still returns `rel_proto0001`.

- [ ] **Step 5: A stale ETag is refused (Review Focus 2)**

Run:
```bash
E=$(aws cloudfront-keyvaluestore describe-key-value-store --kvs-arn "$ARN" --query ETag --output text)
aws cloudfront-keyvaluestore put-key --kvs-arn "$ARN" --key live_release --value rel_proto0002 --if-match "$E"
aws cloudfront-keyvaluestore put-key --kvs-arn "$ARN" --key live_release --value rel_proto0001 --if-match "$E"; echo "exit=$?"
```
Expected: the first put succeeds and the second fails with a non-zero exit. `get-key` returns `rel_proto0002`. Record the exact error code, and whether the ETag covers the whole store or only one key. Leave `rel_proto0002` live for Task 5.

- [ ] **Step 6: Check headers, routing and redirect on the live site**

Run:
```bash
U=$(tofu -chdir=prototype/aws-release/infra output -raw url)
curl -sI "$U/" | grep -iE 'cache-control|content-type|strict-transport|x-amz-meta-getspin-release'
curl -sI "$U/assets/index-5c8d1e3f.css" | grep -iE 'cache-control|content-type'
curl -s -o /dev/null -w '%{http_code}\n' "$U/some/page"
curl -s -o /dev/null -w '%{http_code}\n' "$U/assets/missing.js"
curl -s -o /dev/null -w '%{http_code} %{redirect_url}\n' "http://${U#https://}/"
```
Expected:
- `/`: `cache-control: no-cache`, `text/html; charset=utf-8`, a `strict-transport-security` header, and `x-amz-meta-getspin-release: rel_proto0002`
- the CSS file: `public, max-age=31536000, immutable` and `text/css; charset=utf-8`
- `/some/page`: `200`
- `/assets/missing.js`: `404` (Review Focus 4)
- plain HTTP: `301` redirecting to the `https://` URL

---

### Task 5: Old browser tabs keep loading their files

**Files:**
- Create: `prototype/aws-release/scripts/old-tab.sh`

**Interfaces:**
- Consumes: `switch.sh` and `watch.sh` from Task 4.
- Produces: `scripts/old-tab.sh <from-release> <to-release>`.
  1. It switches to `<from>`, using the current value from `get-key` as the expected one, and waits with `watch.sh`.
  2. It saves `/`, and collects every `/assets/...` URL from its `src=` and `href=` attributes.
  3. It switches to `<to>` and waits.
  4. It fetches each saved URL and prints `<code> <url>`.
  5. It exits `1` unless every code is `200`.

- [ ] **Step 1: Implement `old-tab.sh`**

- [ ] **Step 2: A tab from an older release, after a deploy**

Run: `$S/old-tab.sh rel_proto0001 rel_proto0002`
Expected: `200` for `/assets/index-3f9a1c2b.css` and `/assets/index-7b2e4d10.js`, exit `0`.

- [ ] **Step 3: A tab from a newer release, after a rollback (Review Focus 5)**

Run: `$S/old-tab.sh rel_proto0002 rel_proto0001`
Expected: `200` for `/assets/index-5c8d1e3f.css` and `/assets/index-9a4b6c2e.js`, exit `0`.

---

### Task 6: Conditional write from AWS SDK for Go v2

**Files:**
- Create: `prototype/aws-release/kvsprobe/go.mod` (module `kvsprobe`, `go 1.27`; a separate module, so the main `go.mod` gains no AWS dependency yet)
- Create: `prototype/aws-release/kvsprobe/main.go`

**Interfaces:**
- Consumes: the `kvs_arn` output.
- Produces: `go run . <kvs-arn>`. It prints the five lines below and exits `0` only when they come out as expected.

- [ ] **Step 1: Implement `main()`**

- Load the config with `config.LoadDefaultConfig`.
- Create the client with `cloudfrontkeyvaluestore.NewFromConfig`.
- Then:
  1. `DescribeKeyValueStore`: print `etag <value>`.
  2. `GetKey(live_release)`: print `live <value>`.
  3. `PutKey` with the same value and `IfMatch` set to that ETag: print `put ok`.
  4. `PutKey` again with the old ETag: print `stale put refused <error code>`, using `errors.As` with `smithy.APIError`.
  5. `GetKey`: print `live <value>`, which must equal line 2.

- [ ] **Step 2: Run it**

Run: `cd prototype/aws-release/kvsprobe && go mod tidy && go vet ./... && go run . "$ARN"`
Expected: the five lines, with `stale put refused` followed by the same error code as Task 4, Step 5. Record:
- whether the SDK's default credential chain picked up the `aws login` session from `AWS_PROFILE` with no extra code (B2 depends on this)
- whether SigV4A signing worked with no extra setup
- which SDK module versions `go.mod` resolved

---

### Task 7: Losing local state and getting it back

**Files:** none (commands only; results go to the findings).

**Interfaces:**
- Consumes: the applied infrastructure and the state at `~/.getspin-prototype/terraform.tfstate`.

- [ ] **Step 1: Back up the state, then delete it**

Run:
```bash
cp ~/.getspin-prototype/terraform.tfstate ~/.getspin-prototype/backup.tfstate
rm ~/.getspin-prototype/terraform.tfstate
tofu -chdir=prototype/aws-release/infra plan -var account_id=<id> -var region=<region>
```
Expected: the plan proposes creating every resource again. Do not apply it. This is the duplicate that §9.2 forbids.

- [ ] **Step 2: Find the project's existing resources by tag**

Run:
```bash
aws resourcegroupstaggingapi get-resources --region us-east-1 --tag-filters Key=project,Values=getspin-proto Key=managed-by,Values=getspin --query 'ResourceTagMappingList[].ResourceARN'
aws resourcegroupstaggingapi get-resources --region <region> --tag-filters Key=project,Values=getspin-proto Key=managed-by,Values=getspin --query 'ResourceTagMappingList[].ResourceARN'
```
Expected: the distribution ARN from `us-east-1` and the bucket ARN from `<region>`. Record which of the four resource types appear. The function and KeyValueStore may not support tags. If they don't, record how getSpin would find them by name instead.

- [ ] **Step 3: Restore the backup**

Run: `cp ~/.getspin-prototype/backup.tfstate ~/.getspin-prototype/terraform.tfstate && chmod 600 ~/.getspin-prototype/terraform.tfstate && tofu -chdir=prototype/aws-release/infra plan -var account_id=<id> -var region=<region> -detailed-exitcode`
Expected: exit `0`, `No changes.`

---

### Task 8: Findings, the draft release policy, and teardown

**Files:**
- Create: `docs/aws-prototype.md`
- Create: `prototype/aws-release/release-policy.json`

- [ ] **Step 1: Write `release-policy.json`**

The policy allows only what `publish.sh`, `switch.sh` and `kvsprobe` called:
- `s3:PutObject` and `s3:GetObject` on `<bucket>/releases/*` and `<bucket>/shared/*`
- `s3:ListBucket` on `<bucket>`
- `cloudfront-keyvaluestore:DescribeKeyValueStore`, `GetKey` and `PutKey` on the KeyValueStore ARN

Mark the file as a draft that was not tested under a restricted role. That check belongs to B2.

- [ ] **Step 2: Write `docs/aws-prototype.md`** with these sections, each stating a measured result or a decision:

1. **How to run it again:** the commands from Tasks 1 to 7.
2. **Measurements:**
   - distribution creation time
   - first-publish, switch and rollback times (min, median and max)
   - OpenTofu and provider versions
3. **The pointer write:**
   - whether the ETag covers the whole store or one key
   - the error code for a conflict
   - the read-then-write order `switch.sh` uses, and why it detects another machine's publish (§9.3)
4. **Routing:** the spa and multi_page results, and that a routing change is an infrastructure change.
5. **Shared asset path (§11.3 open question):**
   - the `shared/<path>` decision
   - that the function must use the same per-framework hashed-file rule as `internal/artifact/files.go`, generated from one source and not hand-copied
   - that a collision fails closed
   - that release cleanup (B7) must keep a shared file while any retained release's manifest lists it
6. **TLS and compression:**
   - The default CloudFront certificate cannot use a modern minimum TLS policy, so §11.1's "modern TLS policy" needs the custom-domain phase or a spec change.
   - The fixture files are below CloudFront's 1,000-byte compression floor, so compression was not checked.
7. **Finding resources by tag:** which types the tagging API returned, and how missing-state detection (B8) has to look up the others.
8. **Go SDK:** whether it picked up the `aws login` session, the SigV4A result, and the module versions.
9. **Proposed changes to the spec and contracts,** for both people to review. Examples: the TLS wording in §11.1, closing open question §11.3, and anything the domain types are missing.
10. **Cost** of running the prototype, from the billing console.

- [ ] **Step 3: Tear down**

Run: `tofu -chdir=prototype/aws-release/infra destroy -var account_id=<id> -var region=<region>` then `rm -rf ~/.getspin-prototype`
Expected: `Destroy complete!` Afterwards, both `get-resources` calls from Task 7, Step 2 return `[]`.

- [ ] **Step 4: Check the main module is untouched**

Run: `make check`
Expected: the same passing output as before the prototype. `git status` shows changes only under `prototype/`, `docs/` and `.gitignore`.
