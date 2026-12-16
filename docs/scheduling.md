# Scheduling

The tool needs a network path to the **test** instance on port 1433. Restores and deletes go through Azure's public management API, but `DBCC CHECKDB` and the data checks are SQL connections, so whatever runs the tool must be inside (or peered with) the test instance's VNet.

> Azure Automation cloud runbooks cannot reach a private instance. Their sandbox runs outside your VNet, and Microsoft's answer for that is a Hybrid Runbook Worker, which is a VM.

Typical schedule: **point-in-time weekly**, **long-term retention monthly**.

## Azure Container Apps Job (recommended)

Serverless: a container starts on schedule inside your VNet, runs the test and exits. There is no VM to patch, and nobody can log in and borrow the identity. Cost is per second of run time, usually within the monthly free grant.

Prerequisites: a Container Apps environment in a subnet that can reach the test instance, and a user-assigned managed identity with the permissions in [permissions.md](permissions.md).

See [`deploy/container-apps/create-jobs.sh`](../deploy/container-apps/create-jobs.sh). It creates two scheduled jobs from the public image `ghcr.io/aquibsayyed9/db-backup-verifier`.

Logs go to the environment's Log Analytics workspace. For alerts on crashes (the tool alerts on test failures itself), add an Azure Monitor alert on failed job executions.

## Linux VM: systemd timer

```bash
sudo install -m 0755 db-backup-verifier /usr/local/bin/
sudo install -d -m 0750 /etc/db-backup-verifier /var/lib/db-backup-verifier
sudo install -m 0640 restore.env /etc/db-backup-verifier/restore.env
sudo cp deploy/linux/db-backup-verifier@.service deploy/linux/db-backup-verifier-*.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now db-backup-verifier-pitr.timer db-backup-verifier-ltr.timer
```

Run once by hand: `sudo systemctl start db-backup-verifier@pitr`. Logs: `journalctl -u db-backup-verifier@pitr`.

On an Azure VM, attach a user-assigned managed identity and set `AZURE_CLIENT_ID` in `restore.env`.

## Windows VM: Task Scheduler

```powershell
# elevated PowerShell, with db-backup-verifier.exe and restore.env in C:\db-backup-verifier
powershell -ExecutionPolicy Bypass -File deploy\windows\register-tasks.ps1 -Dir C:\db-backup-verifier
```

This creates two tasks running as SYSTEM. With a managed identity on the VM, nobody needs to be logged in.

> Interactive runs: if you click inside a PowerShell window while the tool runs, Windows "QuickEdit" pauses its output until you press Enter. Scheduled runs have no window and are not affected.

## GitHub Actions

Use a self-hosted runner inside the VNet (GitHub-hosted runners cannot reach a private instance). See [`deploy/github-actions/restore-test.yml`](../deploy/github-actions/restore-test.yml).

## Knowing when it did not run

Every option above alerts when a test **fails**. To catch a test that **did not run at all** (VM off, job disabled), alert on the absence of a recent pass. With `RESULTS_DB` set, the Grafana alert in [grafana.md](grafana.md) does exactly that.
