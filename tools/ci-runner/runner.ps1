<#
The PC runner's controller (docs/ci-runner.md).

  runner.ps1 start         take CI jobs, in a window of its own
  runner.ps1 stop          take no new jobs, finish the ones running, then exit
  runner.ps1 stop -Now     stop at once; GitHub's machines redo the unfinished runs
  runner.ps1 status        what it is doing
  runner.ps1 build         rebuild the VM image (start does it when it is a week old)

It watches GitHub for queued jobs that ask for the label vaultdrive-pc (or -big, for the
web app builds) and boots one throwaway VM per job (vm.sh, in WSL), as many as fit in
memory. With no job queued nothing runs. GitHub access is
this user's own gh login; it stays on the Windows side and never enters a VM, which gets
only a registration good for one job.
#>
param(
    [Parameter(Position = 0)][ValidateSet('start', 'stop', 'status', 'build', 'run')][string]$Command = 'status',
    [switch]$Now,
    # What all VMs together may use. WSL gets half of the PC's memory by default,
    # and its own containers need some of that.
    [int]$BudgetMB = 12288
)
$ErrorActionPreference = 'Stop'
$repo = 'naifqarni/vaultdrive'
$owner = $repo.Split('/')[0]
# The VM for each label: processor threads and memory.
$sizes = @{
    'vaultdrive-pc'     = @{ Cpus = 5; MemMB = 4096 }
    'vaultdrive-pc-big' = @{ Cpus = 12; MemMB = 10240 }
}
$distro = 'Ubuntu'
$events = 'pull_request', 'push', 'workflow_dispatch'
$state = Join-Path $PSScriptRoot 'state'
$stopFile = Join-Path $state 'stop'
$log = Join-Path $state 'runner.log'
$minFreeGB = 5          # disk space, on the drive that holds WSL's disk
$spareMB = 4096         # memory Windows must have left after a VM has started
$patience = 5           # minutes a job may wait for memory or disk before GitHub gets it
New-Item -ItemType Directory -Force $state | Out-Null

function Say($text) {
    $line = '{0:yyyy-MM-dd HH:mm:ss}  {1}' -f (Get-Date), $text
    Write-Host $line
    Add-Content -Path $log -Value $line -Encoding utf8
}

# gh prints errors on stderr; the exit code decides. Returns $null on failure.
function Invoke-Gh([string[]]$GhArgs) {
    $old = $ErrorActionPreference; $ErrorActionPreference = 'Continue'
    try { $out = & gh api @GhArgs 2>$null; $ok = $LASTEXITCODE -eq 0 } finally { $ErrorActionPreference = $old }
    if (-not $ok) { return $null }
    return ($out -join "`n")
}
function Get-Gh([string]$Path) {
    $t = Invoke-Gh @("repos/$repo/$Path")
    if ($null -eq $t) { throw "GitHub did not answer: $Path" }
    return ($t | ConvertFrom-Json)
}

# The repository variable CI_PC tells the workflows whether to send jobs here:
# "on <unix time>", renewed every minute; "draining <unix time>" while it only
# finishes what it has; or "off". Older than three minutes counts as off, so a PC
# that sleeps or loses power is skipped.
function Publish-State([string]$Value) {
    if ($null -eq (Invoke-Gh @('-X', 'PATCH', "repos/$repo/actions/variables/CI_PC", '-f', "value=$Value"))) {
        if ($null -eq (Invoke-Gh @('-X', 'POST', "repos/$repo/actions/variables", '-f', 'name=CI_PC', '-f', "value=$Value"))) {
            Say 'could not update CI_PC; jobs go to GitHub until it works again'
        }
    }
}
function Get-UnixTime { [DateTimeOffset]::UtcNow.ToUnixTimeSeconds() }

function Invoke-Wsl([string[]]$WslArgs) {
    $old = $ErrorActionPreference; $ErrorActionPreference = 'Continue'
    try { & wsl.exe -d $distro -u root -e @WslArgs } finally { $ErrorActionPreference = $old }
}

function Get-OurJobs {
    # Runs that are under way, and their jobs that ask for this PC.
    $runs = @()
    foreach ($s in 'queued', 'in_progress') { $runs += (Get-Gh "actions/runs?status=$s&per_page=50").workflow_runs }
    foreach ($r in ($runs | Sort-Object id -Unique)) {
        # Fork pull requests, other people's and bots' runs never get a VM.
        $trusted = $r.head_repository.full_name -eq $repo -and $r.actor.login -eq $owner -and
            $r.triggering_actor.login -eq $owner -and $events -contains $r.event
        foreach ($j in (Get-Gh "actions/runs/$($r.id)/jobs?per_page=100").jobs) {
            $label = @($j.labels | Where-Object { $sizes.ContainsKey($_) })[0]
            if ($label -and $j.status -ne 'completed') {
                [pscustomobject]@{ Run = $r.id; Id = $j.id; Label = $label; Job = $j.name; Status = $j.status; Runner = $j.runner_name; Trusted = $trusted; Workflow = $r.name; Branch = $r.head_branch }
            }
        }
    }
}

# Windows ends WSL, with everything in it, when memory runs out, so this counts what
# Windows can still promise (the commit limit), not what happens to be unused.
function Test-Room([int]$MemMB) {
    $free = (Get-CimInstance Win32_OperatingSystem).FreeVirtualMemory / 1KB
    if ($free -lt $MemMB + $spareMB) { return 'only {0:n0} MB of memory left' -f $free }
    $disk = (Get-PSDrive $vmDrive).Free / 1GB
    if ($disk -lt $minFreeGB) { return 'only {0:n1} GB of disk left on {1}:' -f $disk, $vmDrive }
    return ''
}

function Start-JobVM([string]$Label) {
    $size = $sizes[$Label]
    $name = 'pc-' + [guid]::NewGuid().ToString('N').Substring(0, 10)
    $t = Invoke-Gh @('-X', 'POST', "repos/$repo/actions/runners/generate-jitconfig", '-f', "name=$name",
        '-F', 'runner_group_id=1', '-f', "labels[]=$Label", '-f', 'work_folder=_work')
    if ($null -eq $t) { Say 'GitHub gave no runner registration'; return $null }
    $reg = $t | ConvertFrom-Json
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = 'wsl.exe'
    $psi.Arguments = "-d $distro -u root -e /opt/vdci/vm.sh run $name $($size.Cpus) $($size.MemMB)"
    $psi.UseShellExecute = $false; $psi.CreateNoWindow = $true
    $psi.RedirectStandardInput = $true; $psi.RedirectStandardOutput = $true; $psi.RedirectStandardError = $true
    $p = [System.Diagnostics.Process]::Start($psi)
    $out = $p.StandardOutput.ReadToEndAsync(); $err = $p.StandardError.ReadToEndAsync()
    # On stdin, so it is in no command line and no file on Windows.
    $p.StandardInput.Write($reg.encoded_jit_config); $p.StandardInput.Close()
    return [pscustomobject]@{ Name = $name; Process = $p; Out = $out; Err = $err; RunnerId = $reg.runner.id; Started = Get-Date; Job = ''; Label = $Label; MemMB = $size.MemMB }
}

# Runs with unfinished jobs for this PC: cancel them and start them over. The
# fresh run sees CI_PC off and uses GitHub's machines.
function Restart-StrandedRuns {
    $ids = @(Get-OurJobs | Where-Object Trusted | Select-Object -ExpandProperty Run -Unique)
    foreach ($id in $ids) {
        Say "moving run $id to GitHub's machines"
        Invoke-Gh @('-X', 'POST', "repos/$repo/actions/runs/$id/cancel") | Out-Null
        for ($i = 0; $i -lt 40; $i++) {
            if ((Get-Gh "actions/runs/$id").status -eq 'completed') { break }
            if ($i -eq 12) { Invoke-Gh @('-X', 'POST', "repos/$repo/actions/runs/$id/force-cancel") | Out-Null }
            Start-Sleep 5
        }
        if ($null -eq (Invoke-Gh @('-X', 'POST', "repos/$repo/actions/runs/$id/rerun"))) { Say "could not restart run $id" }
    }
}

function Test-Running {
    $m = New-Object System.Threading.Mutex($false, 'Local\vaultdrive-ci-runner')
    try {
        try { $free = $m.WaitOne(0) } catch [System.Threading.AbandonedMutexException] { $free = $true }
        if ($free) { $m.ReleaseMutex() }
        return -not $free
    } finally { $m.Dispose() }
}

function Update-Image {
    Say 'building the VM image (about 10 minutes)'
    $src = (Invoke-Wsl @('wslpath', '-a', $PSScriptRoot.Replace('\', '/'))).Trim()
    Invoke-Wsl @('bash', "$src/vm.sh", 'install', $src)
    if ($LASTEXITCODE -ne 0) { throw 'installing the VM scripts failed' }
    Invoke-Wsl @('/opt/vdci/vm.sh', 'build', $repo)
    if ($LASTEXITCODE -ne 0) { throw 'building the VM image failed' }
}

function Start-Loop {
    $mutex = New-Object System.Threading.Mutex($false, 'Local\vaultdrive-ci-runner')
    try { $mine = $mutex.WaitOne(0) } catch [System.Threading.AbandonedMutexException] { $mine = $true }
    if (-not $mine) { Say 'already running'; return }
    $Host.UI.RawUI.WindowTitle = 'vaultdrive CI runner'
    Remove-Item $stopFile -ErrorAction SilentlyContinue
    Add-Type -Namespace Vd -Name Power -MemberDefinition '[DllImport("kernel32.dll")] public static extern uint SetThreadExecutionState(uint f);'
    $vmDrive = (Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Lxss\*' | Where-Object DistributionName -eq $distro).BasePath.Replace('\\?\', '').Substring(0, 1)
    $vms = @(); $last = ''; $lastAt = [datetime]::MinValue; $blockedSince = $null
    try {
        # VMs of a window that was closed.
        Invoke-Wsl @('/opt/vdci/vm.sh', 'kill-all') | Out-Null
        $age = [int](Invoke-Wsl @('/opt/vdci/vm.sh', 'info'))
        if ($age -lt 0 -or $age -gt 168) { Update-Image }
        Say "ready, with $BudgetMB MB for jobs. Stop with stop.cmd."
        while ($true) {
            $stopping = Test-Path $stopFile
            if ($stopping -and (Get-Content $stopFile -TotalCount 1) -eq 'now') { Say 'stopped'; return }
            foreach ($v in @($vms | Where-Object { $_.Process.HasExited })) {
                foreach ($l in ($v.Out.Result + $v.Err.Result) -split "`n") { if ($l.Trim()) { Say "  $($v.Name): $($l.Trim())" } }
                Say ('{0} finished after {1:n0} s: {2}' -f $v.Name, ((Get-Date) - $v.Started).TotalSeconds, $v.Job)
                # A VM that got no job leaves its registration behind.
                Invoke-Gh @('-X', 'DELETE', "repos/$repo/actions/runners/$($v.RunnerId)") | Out-Null
                $vms = @($vms | Where-Object { $_ -ne $v })
            }
            try {
                $jobs = @(Get-OurJobs)
                foreach ($v in $vms) {
                    $j = $jobs | Where-Object Runner -eq $v.Name | Select-Object -First 1
                    if ($j -and -not $v.Job) { $v.Job = "$($j.Workflow) / $($j.Job) ($($j.Branch))"; Say "$($v.Name) runs $($v.Job)" }
                    # GitHub hands a job to any free runner with the label. The VM refuses
                    # foreign jobs itself (job-started.sh); this is the check it can't touch.
                    if ($j -and -not $j.Trusted) { Say "$($v.Name) got a foreign job: killed"; Invoke-Wsl @('/opt/vdci/vm.sh', 'kill', $v.Name) }
                    # Its job was cancelled before it came: don't wait for another.
                    if (-not $v.Job -and ((Get-Date) - $v.Started).TotalMinutes -gt 5) { Invoke-Wsl @('/opt/vdci/vm.sh', 'kill', $v.Name) }
                }
                # Oldest first, and nothing overtakes a big job that waits for room.
                $queued = @($jobs | Where-Object { $_.Status -eq 'queued' -and $_.Trusted } | Sort-Object Id)
                $waiting = @{}
                foreach ($l in $sizes.Keys) { $waiting[$l] = @($vms | Where-Object { -not $_.Job -and $_.Label -eq $l }).Count }
                $blocked = ''
                foreach ($q in $queued) {
                    if ($waiting[$q.Label] -gt 0) { $waiting[$q.Label]--; continue }
                    $need = $sizes[$q.Label].MemMB
                    if (($vms | Measure-Object MemMB -Sum).Sum + $need -gt $BudgetMB) { break }
                    $blocked = Test-Room $need
                    if ($blocked) { break }
                    $v = Start-JobVM $q.Label
                    if ($v) { $vms += $v } else { break }
                    Start-Sleep 3
                }
                # A full PC that runs nothing gives its jobs back. It stays off until then.
                if ($blocked -and $vms.Count -eq 0) {
                    if (-not $blockedSince) { $blockedSince = Get-Date; Say "waiting: $blocked" }
                    elseif (((Get-Date) - $blockedSince).TotalMinutes -gt $patience) {
                        Say "giving up for now: $blocked"; Publish-State 'off'; $last = 'off'; Restart-StrandedRuns; $blockedSince = $null
                    }
                } elseif (-not $blocked) { $blockedSince = $null }
                $word = if ($stopping) { 'draining' } elseif (Test-Room $sizes['vaultdrive-pc'].MemMB) { if ($vms.Count -or $queued.Count) { 'draining' } else { 'off' } } else { 'on' }
                if ($word -ne $last -or ((Get-Date) - $lastAt).TotalSeconds -gt 55) {
                    if ($word -ne $last) { Say "CI jobs: $word" }
                    Publish-State $(if ($word -eq 'off') { 'off' } else { "$word $(Get-UnixTime)" }); $last = $word; $lastAt = Get-Date
                }
                if ($stopping -and $vms.Count -eq 0 -and $queued.Count -eq 0) { Say 'stopped: no jobs left'; return }
            } catch { Say "will retry: $($_.Exception.Message)" }
            # Keep the PC awake only while a job runs.
            [Vd.Power]::SetThreadExecutionState($(if ($vms.Count) { [uint32]2147483649 } else { [uint32]2147483648 })) | Out-Null
            Start-Sleep 12
        }
    } finally {
        Publish-State 'off'
        Invoke-Wsl @('/opt/vdci/vm.sh', 'kill-all') | Out-Null
        $mutex.ReleaseMutex(); $mutex.Dispose()
    }
}

switch ($Command) {
    'run' { Start-Loop }
    'build' { Update-Image }
    'start' {
        if (Test-Running) { Write-Host 'The CI runner is already on.'; break }
        Start-Process powershell.exe -WindowStyle Minimized -ArgumentList '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', "`"$PSCommandPath`"", 'run', '-BudgetMB', $BudgetMB
        Write-Host 'CI runner on. It has its own minimized window; stop.cmd stops it.'
    }
    'stop' {
        if ($Now) {
            Set-Content $stopFile 'now'
            Publish-State 'off'
            Invoke-Wsl @('/opt/vdci/vm.sh', 'kill-all') | Out-Null
            for ($i = 0; $i -lt 30 -and (Test-Running); $i++) { Start-Sleep 1 }
            Restart-StrandedRuns
            Write-Host "CI runner off. GitHub's machines have the rest."
        } elseif (Test-Running) {
            Set-Content $stopFile 'drain'
            Write-Host 'CI runner stopping: it takes no new jobs and exits when the running ones are done. "stop.cmd -Now" stops at once.'
        } else {
            Publish-State 'off'
            Write-Host 'The CI runner was not on.'
        }
    }
    'status' {
        $on = Test-Running
        Write-Host ('CI runner: ' + $(if ($on) { 'on' } else { 'off' }))
        if ($on) { Write-Host ('VMs running: ' + (@(Invoke-Wsl @('/opt/vdci/vm.sh', 'list')) -join ', ')) }
        if (Test-Path $log) { Get-Content $log -Tail 8 }
    }
}
