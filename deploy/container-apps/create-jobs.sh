#!/usr/bin/env bash
# Creates two scheduled Azure Container Apps jobs (weekly PITR, monthly LTR).
#
# Prerequisites:
#   - a Container Apps environment in a VNet subnet that can reach the test instance on 1433
#   - a user-assigned managed identity with the permissions in docs/permissions.md
# Cron expressions are UTC.
set -euo pipefail

RG="my-jobs-rg"
ENVIRONMENT="my-containerapps-env"
IDENTITY_ID="/subscriptions/<sub>/resourceGroups/<rg>/providers/Microsoft.ManagedIdentity/userAssignedIdentities/<name>"
IDENTITY_CLIENT_ID="<client-id-of-that-identity>"
IMAGE="ghcr.io/aquibsayyed9/db-backup-verifier:latest"
SLACK_WEBHOOK_URL=""   # optional

SETTINGS=(
  AZURE_CLIENT_ID="$IDENTITY_CLIENT_ID"
  SRC_SUBSCRIPTION_ID="<prod-sub>" SRC_RG="<prod-rg>" SRC_MI="<prod-mi>" SRC_DB="<database>"
  DST_SUBSCRIPTION_ID="<test-sub>" DST_RG="<test-rg>" DST_MI="<test-mi>"
  # CHECK_NONEMPTY_TABLES="dbo.Customers" CHECK_FRESHNESS_TABLE="dbo.AuditLog" CHECK_FRESHNESS_COLUMN="CreatedAt"
  # RESULTS_DB="Ops"
  # EVIDENCE_STORAGE_ACCOUNT="<account>" EVIDENCE_CONTAINER="restore-tests"
)

create_job () {
  local name="$1" mode="$2" cron="$3"
  local secret_args=() env_args=("${SETTINGS[@]}" MODE="$mode" RUN_ID="$name")
  if [[ -n "$SLACK_WEBHOOK_URL" ]]; then
    secret_args=(--secrets "slack-webhook=$SLACK_WEBHOOK_URL")
    env_args+=(SLACK_WEBHOOK_URL=secretref:slack-webhook)
  fi
  az containerapp job create \
    --name "$name" --resource-group "$RG" --environment "$ENVIRONMENT" \
    --trigger-type Schedule --cron-expression "$cron" \
    --replica-timeout 28800 --replica-retry-limit 0 --parallelism 1 --replica-completion-count 1 \
    --image "$IMAGE" --cpu 0.5 --memory 1Gi \
    --mi-user-assigned "$IDENTITY_ID" \
    "${secret_args[@]}" --env-vars "${env_args[@]}"
}

create_job backup-verify-pitr pitr "23 1 * * 6"   # Saturdays 01:23 UTC
create_job backup-verify-ltr  ltr  "47 1 2 * *"   # 2nd of the month 01:47 UTC

echo "Run one now: az containerapp job start -n backup-verify-pitr -g $RG"
