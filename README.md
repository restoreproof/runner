# restoreproof CLI

`restoreproof` restores your latest backup into a throwaway database, runs
verification checks, measures restore time (RTO) and backup age (RPO), and
reports the result to [RestoreProof](https://restoreproof.org). Backup data
never leaves your infrastructure; only metadata (check results, timings,
checksums, row counts) is sent.

```
restoreproof drill    [--config restoreproof.yml] [--drill NAME] [--no-report] [--output report.json]
restoreproof validate [--config restoreproof.yml]
restoreproof version
```

Exit codes: `0` all drills passed, `1` a drill failed or errored, `2` config or
usage error (including a rejected API key). With several drills, `--output`
writes a JSON array; with one, a single object.

## Try it in a minute

You need Docker and nothing else: no account, no API key, no cloud credentials.
The demo restores a small sample dump into a throwaway Postgres container and
runs five checks against it.

```
git clone https://github.com/restoreproof/runner && cd runner
go build -o restoreproof ./cmd/restoreproof   # or download a release binary
./restoreproof drill --config examples/local-demo/restoreproof.yml
```

```
Drill local-demo (postgres 16): PASSED
  STATUS  CHECK                       OBSERVED  EXPECTED  DETAIL
  PASSED  restore completed                               psql exit 0, 0 errors
  PASSED  min_tables                  2         >= 2
  PASSED  public.customers rows       200       >= 200
  PASSED  public.orders rows          1000      >= 1000
  PASSED  every order has a customer  true      true
  PASSED  RTO                         0s        <= 120s
```

Point `source` at your own backup next. To keep a history, get alerts on failed
and missed drills, and download signed evidence packs for SOC 2 and ISO 27001,
set `RESTOREPROOF_API_KEY` from [restoreproof.org](https://restoreproof.org).

## Configuration

```yaml
version: 1
drills:
  - name: prod-postgres
    engine: postgres            # postgres or mysql
    engine_version: "16"        # docker image tag of the throwaway database
    format: custom              # postgres: custom or plain; mysql: plain
    source:
      s3:                       # exactly one of s3, file or command
        bucket: my-backups
        prefix: pg/prod/        # the newest object under the prefix is restored
        region: eu-central-1
    checks:
      min_tables: 10
      tables:
        - name: public.users
          min_rows: 1000
      queries:
        - name: recent orders exist
          sql: "select count(*) > 0 from orders where created_at > now() - interval '2 days'"
      max_restore_seconds: 900   # RTO target
      max_backup_age_hours: 26   # RPO target
```

Full reference: [restoreproof.org/docs/config](https://restoreproof.org/docs/config).

| | Supported |
|---|---|
| Engines | PostgreSQL (`pg_dump` custom or plain format), MySQL (plain SQL dump) |
| Compression | gzip is detected and unpacked automatically |
| Sources | S3 and S3-compatible storage (Cloudflare R2, Backblaze B2, MinIO), a local file, or the output of a command |
| Where it runs | GitHub Actions (Linux runners), GitLab CI or any CI with Docker, Kubernetes CronJob |

## What leaves your infrastructure

The backup and the restored database stay where the runner runs. When an API key
is set, the runner sends check results, timings, the backup's location, checksum,
size and age, table names with row counts, and the CI run and host the drill ran
on. The exact field list is on the
[security page](https://restoreproof.org/security).

## Environment

| Variable | Purpose |
|---|---|
| `RESTOREPROOF_API_KEY` | Report results. If unset, the drill runs locally and only prints. |
| `RESTOREPROOF_API_URL` | API base URL (default `https://restoreproof.org`). |
| `RESTOREPROOF_TARGET_DSN` | Restore into this database instead of starting docker (Kubernetes sidecar, CI service containers). Postgres: `postgres://user:pass@host:5432/db`; MySQL: `user:pass@tcp(host:3306)/db`. One drill per run (use `--drill NAME`). |

S3 credentials come from the standard AWS environment variables / credential
chain. Set `source.s3.endpoint` for Cloudflare R2, Backblaze B2 or MinIO.

By default the database is a `docker run --rm -d` container on a random
localhost port with a random password, always removed afterwards. With
`RESTOREPROOF_TARGET_DSN` the client tools (`pg_restore`/`psql`/`mysql`) must be
installed on the host; the container image already includes them.

## GitHub Actions

```yaml
name: restore-drill
on:
  schedule:
    - cron: "0 4 * * *"
  workflow_dispatch:

permissions:
  id-token: write   # GitHub identity token: AWS role, and the RestoreProof report (no secret)
  contents: read

jobs:
  drill:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - uses: aws-actions/configure-aws-credentials@v4
        with:
          role-to-assume: arn:aws:iam::123456789012:role/restoreproof-read-backups
          aws-region: eu-central-1

      - uses: restoreproof/runner@v1
        with:
          config: restoreproof.yml
```

No API key is needed: with `id-token: write`, the action runs the drill with
`--no-report --output`, then requests a GitHub OIDC token (audience: the
`api-url` origin) immediately before uploading each report, so a drill longer
than the token's lifetime still reports. RestoreProof verifies the token and
records which repository, workflow, commit and run sent the report. Reports
from an account nobody has claimed yet are kept until you sign in at
restoreproof.org with GitHub and claim the account. Passing `api-key` (or
setting `RESTOREPROOF_API_KEY`) keeps the previous behaviour. Reporting with
the token needs `jq` on the runner (preinstalled on GitHub-hosted runners).

The action downloads the release binary (`restoreproof_linux_<arch>.tar.gz`),
verifies it against `checksums.txt`, and runs `restoreproof drill`. Inputs:
`config` (default `restoreproof.yml`), `drill`, `api-key`, `api-url`, `version`
(default `latest`). A job summary is written to the workflow run.

The IAM role needs `s3:ListBucket` on the bucket and `s3:GetObject` on the
backup prefix. Docker is preinstalled on GitHub-hosted Ubuntu runners.

## Kubernetes

See [`deploy/k8s/cronjob.yaml`](deploy/k8s/cronjob.yaml) and the Helm chart in
[`deploy/helm/restoreproof`](deploy/helm/restoreproof). The image is
`ghcr.io/restoreproof/runner`.

## Development

```
go vet ./... && go test ./...
CGO_ENABLED=0 go build -o bin/restoreproof ./cmd/restoreproof
```
