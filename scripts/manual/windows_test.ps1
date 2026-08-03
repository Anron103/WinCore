# windows_test.ps1 — the Windows half of KB-7, which nothing on Linux can check.
#
# WHY THIS FILE EXISTS
#   KB-7 is "module processes got orphaned", and it is marked PARTLY FIXED:
#   the Unix process-group path is exercised by all six module harnesses on
#   every autotest run, and the Windows path — a job object with
#   JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, in core/internal/module/grpcmodule/
#   reap_windows.go — has never been verified by anything.
#
#   Windows is the case that makes reaping necessary rather than tidy. There is
#   no SIGTERM, so Core only gets to unwind on a console Ctrl+C. Closing the
#   console window, ending Core from Task Manager, and `taskkill /F` are each
#   the kill -9 case, and each one used to leave every spawned module running,
#   holding its port, so the next Core start failed to bind.
#
#   The job object is enforced by the kernel, so it holds even when no Go code
#   runs on the way out. That claim is untested. This script tests it.
#
# REQUIRES
#   - Windows 10 / Server 2019 or newer. Not WSL — WSL is Linux and exercises
#     the reap_unix.go path, which is already covered.
#   - Go 1.22.x for windows/amd64 (`go version` must report windows).
#   - This repository, checked out natively (not on a \\wsl$ share).
#   - A free TCP port; the script uses 8241 and 8242.
#   - PowerShell 5.1 or 7.x. Run as a normal user; no elevation needed.
#
# RUN, from the repository root
#   powershell -ExecutionPolicy Bypass -File .\scripts\manual\windows_test.ps1
#
# EXPECTED OUTPUT
#   PASS  build: nexuscore and ping built for windows/amd64
#   PASS  start: ping module is running as a child process
#   PASS  graceful: Stop left no ping process behind
#   PASS  ungraceful: taskkill /F on Core killed the module too (job object held)
#   PASS  port: the module's port was released
#   == windows_test: 5 passed, 0 failed ==
#
#   Check 4 is the one that matters. If it FAILS, the job object is not being
#   created or not being assigned — attachToJob is called after cmd.Start and
#   deliberately treats its own failure as non-fatal, so a broken job object
#   produces a perfectly healthy-looking Core. Look for the warning it logs at
#   start, then read reap_windows.go.
#
# WHAT A PASS DOES NOT COVER
#   Closing the console window and ending the task from Task Manager are the
#   two other ungraceful exits. Both go through the same job-object mechanism as
#   taskkill /F, so this covers the mechanism, not every route into it. If you
#   have five spare minutes, do them by hand and confirm no ping.exe survives.

$ErrorActionPreference = 'Continue'
$script:pass = 0
$script:fail = 0
function Ok  ($m) { Write-Host "PASS  $m"; $script:pass++ }
function Bad ($m, $d) { Write-Host "FAIL  $m"; if ($d) { Write-Host "        $d" }; $script:fail++ }

if (-not (Test-Path 'go.work')) { Write-Error 'windows_test: run me from the repository root'; exit 2 }
if (-not (Get-Command go -ErrorAction SilentlyContinue)) { Write-Error 'windows_test: go is not on PATH'; exit 2 }
if ((go env GOOS) -ne 'windows') { Write-Error "windows_test: GOOS is $(go env GOOS), not windows — this is the wrong host"; exit 2 }
$bin = Join-Path $env:TEMP "nexuscore-wintest-$PID"
New-Item -ItemType Directory -Force -Path $bin | Out-Null

Write-Host "== 1. build =="
$buildOk = $true
foreach ($t in @(@('nexuscore.exe','nexuscore/core/cmd/nexuscore'), @('ping.exe','nexuscore/modules/ping'))) {
    $out = go build -o (Join-Path $bin $t[0]) $t[1] 2>&1
    if ($LASTEXITCODE -ne 0) { $buildOk = $false; Bad "build $($t[1])" ($out | Select-Object -First 2) }
}
if ($buildOk) { Ok 'build: nexuscore and ping built for windows/amd64' } else { Write-Host '== cannot continue =='; exit $script:fail }

function Ping-Procs { Get-Process -Name 'ping' -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$bin*" } }

# --- graceful half -----------------------------------------------------------
Write-Host ''
Write-Host '== 2-3. graceful stop =='
# This test is about process reaping, not storage: it runs on memstore and
# needs no database. Clear every ambient NEXUSCORE_* first, so a shell that
# has been used for pg_test.sh cannot point Core at a database and make the
# whole run fail before a module is ever started. Then set exactly what Core
# requires to boot.
Get-ChildItem Env: | Where-Object Name -like 'NEXUSCORE_*' | ForEach-Object {
    Remove-Item "Env:$($_.Name)" -ErrorAction SilentlyContinue
}
$env:NEXUSCORE_WEBHOOK_SECRET   = 'wintest-secret'
$env:NEXUSCORE_LISTEN_ADDR      = '127.0.0.1:8241'
$env:NEXUSCORE_ADMIN_TOKEN      = 'wintest-token'
$env:NEXUSCORE_MODULES          = 'ping'
$env:NEXUSCORE_MODULE_PING_COMMAND = (Join-Path $bin 'ping.exe')

$core = Start-Process -FilePath (Join-Path $bin 'nexuscore.exe') -PassThru -WindowStyle Hidden
Start-Sleep -Seconds 4
try {
    Invoke-RestMethod -Uri 'http://127.0.0.1:8241/api/v1/modules/ping/start' -Method Post `
        -Headers @{ Authorization = 'Bearer wintest-token' } -TimeoutSec 10 | Out-Null
} catch { }
Start-Sleep -Seconds 3

if (Ping-Procs) { Ok 'start: ping module is running as a child process' }
else { Bad 'start: no ping process appeared' 'the module never started; the rest of this script proves nothing' }

try {
    Invoke-RestMethod -Uri 'http://127.0.0.1:8241/api/v1/modules/ping/stop' -Method Post `
        -Headers @{ Authorization = 'Bearer wintest-token' } -TimeoutSec 10 | Out-Null
} catch { }
Start-Sleep -Seconds 3
if (-not (Ping-Procs)) { Ok 'graceful: Stop left no ping process behind' }
else { Bad 'graceful: a ping process survived Stop' 'this is the ordinary path and it is broken; do not read check 4 as meaningful' }

Stop-Process -Id $core.Id -Force -ErrorAction SilentlyContinue
Start-Sleep -Seconds 2

# --- ungraceful half — the actual subject of KB-7 ----------------------------
Write-Host ''
Write-Host '== 4-5. ungraceful kill (the job object) =='
$env:NEXUSCORE_LISTEN_ADDR = '127.0.0.1:8242'
$core2 = Start-Process -FilePath (Join-Path $bin 'nexuscore.exe') -PassThru -WindowStyle Hidden
Start-Sleep -Seconds 4
try {
    Invoke-RestMethod -Uri 'http://127.0.0.1:8242/api/v1/modules/ping/start' -Method Post `
        -Headers @{ Authorization = 'Bearer wintest-token' } -TimeoutSec 10 | Out-Null
} catch { }
Start-Sleep -Seconds 3

if (-not (Ping-Procs)) {
    Bad 'ungraceful: no module was running to orphan' 'check 4 is inconclusive, not passing'
} else {
    # taskkill /F is the kill -9 case: no Go code runs on the way out. Only the
    # kernel-enforced job object can clean up here.
    & taskkill /F /PID $core2.Id 2>&1 | Out-Null
    Start-Sleep -Seconds 5
    if (-not (Ping-Procs)) {
        Ok 'ungraceful: taskkill /F on Core killed the module too (job object held)'
    } else {
        Bad 'ungraceful: the module SURVIVED Core being force-killed' `
            'KB-7 is open on Windows. The job object was not created or not assigned — see attachToJob in reap_windows.go, whose failure is deliberately non-fatal and only logged.'
        Ping-Procs | Stop-Process -Force -ErrorAction SilentlyContinue
    }
}

$held = Get-NetTCPConnection -LocalPort 8242 -State Listen -ErrorAction SilentlyContinue
if (-not $held) { Ok 'port: the module port was released' }
else { Bad 'port: something is still listening on 8242' 'an orphan is holding it; the next Core start will fail to bind' }

Stop-Process -Id $core2.Id -Force -ErrorAction SilentlyContinue
Remove-Item -Recurse -Force $bin -ErrorAction SilentlyContinue

Write-Host ''
Write-Host "== windows_test: $script:pass passed, $script:fail failed =="
exit $script:fail
