# Security notes

A restore test necessarily creates a full copy of production data on the test instance for the length of the run (typically 15 to 60 minutes). The tool keeps the exposure small; the environment around it should too.

**What the tool does**

- Production is accessed only through Azure's management API, with a role that can read backups and nothing else. The tool never opens a SQL connection to production.
- The copy is deleted at the end of every run, pass or fail (unless you set `KEEP_ON_FAILURE`, which tags the copy `restore-test-keep` and leaves it for you to delete). Copies left by interrupted runs are removed by a later run once they are older than the longest a run can take.
- Reports, logs, Slack messages and the results table contain counts, timestamps and durations only, never row data.
- With managed or workload identity there are no stored passwords.

**What you should do**

- Treat the test instance as production for access: no broad human logins, no public endpoint, network access limited to where the tool runs (and Grafana, if used).
- Enable auditing or Defender for SQL on the test instance, so access to the copy is logged like production access.
- Deleted databases keep their own short-term backups on the test instance for that instance's retention period. Keep that retention short.
- Run the tool where people cannot borrow its identity: a container job or a dedicated VM, rather than a shared jump box.
- If evidence goes to Blob Storage, use a container with a time-based immutability policy.
