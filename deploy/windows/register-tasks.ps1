# Creates two scheduled tasks that run db-backup-verifier as SYSTEM:
#   \db-backup-verifier\PITR weekly   Saturdays at -PitrTime
#   \db-backup-verifier\LTR monthly   on day -LtrDay at -LtrTime
# Run in an elevated PowerShell. Re-running replaces the tasks.
# -Dir must contain db-backup-verifier.exe and restore.env.
#Requires -RunAsAdministrator
param(
    [string]$Dir = 'C:\db-backup-verifier',
    [string]$PitrTime = '05:23',
    [int]$LtrDay = 2,
    [string]$LtrTime = '05:47',
    [int]$MaxHours = 8
)
$ErrorActionPreference = 'Stop'
$exe = Join-Path $Dir 'db-backup-verifier.exe'
$cfg = Join-Path $Dir 'restore.env'
foreach ($f in $exe, $cfg) { if (-not (Test-Path $f)) { throw "Not found: $f" } }

$taskPath = '\db-backup-verifier\'
function Register-Test([string]$Name, [string]$Mode, [string[]]$Schedule) {
    # schtasks.exe because the ScheduledTasks cmdlets have no monthly trigger
    & schtasks.exe /Create /F /TN "$taskPath$Name" /RU SYSTEM /RL HIGHEST /TR "`"$exe`"" @Schedule | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "schtasks failed for $Name" }
    $action = New-ScheduledTaskAction -Execute $exe -Argument "run -config `"$cfg`" -mode $Mode" -WorkingDirectory $Dir
    $settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit (New-TimeSpan -Hours $MaxHours) `
        -StartWhenAvailable -MultipleInstances IgnoreNew -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
    Set-ScheduledTask -TaskPath $taskPath -TaskName $Name -Action $action -Settings $settings | Out-Null
    Write-Host "Created $taskPath$Name"
}

Register-Test 'PITR weekly' 'pitr' @('/SC', 'WEEKLY', '/D', 'SAT', '/ST', $PitrTime)
Register-Test 'LTR monthly' 'ltr'  @('/SC', 'MONTHLY', '/D', "$LtrDay", '/ST', $LtrTime)

Write-Host ''
Write-Host "Run one now:  Start-ScheduledTask -TaskPath '$taskPath' -TaskName 'PITR weekly'"
Write-Host "Reports:      $Dir\restore-report\"
