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
  id-token: write   # AWS OIDC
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
          api-key: ${{ secrets.RESTOREPROOF_API_KEY }}
```

The action downloads the release binary (`restoreproof_linux_<arch>.tar.gz`),
verifies it against `checksums.txt`, and runs `restoreproof drill`. Inputs:
`config` (default `restoreproof.yml`), `drill`, `api-key`, `api-url`, `version`
(default `latest`). A job summary is written to the workflow run.

The IAM role needs `s3:ListBucket` on the bucket and `s3:GetObject` on the
backup prefix. Docker is preinstalled on GitHub-hosted Ubuntu runners.

## Kubernetes

See [`deploy/k8s/cronjob.yaml`](../deploy/k8s/cronjob.yaml) and the Helm chart in
[`deploy/helm/restoreproof`](../deploy/helm/restoreproof). The image is
`ghcr.io/restoreproof/runner`.

## Development

```
go vet ./... && go test ./...
CGO_ENABLED=0 go build -o bin/restoreproof ./cmd/restoreproof
```
