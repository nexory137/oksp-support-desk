param(
  [ValidateSet('mixed','heavy','both','profile','pool')][string]$Mode='both',
  [ValidateRange(1,512)][int]$Rate=2,
  [ValidateRange(20,120)][int]$Seconds=30,
  [ValidateRange(2,512)][int]$MaxRate=256,
  [ValidateRange(1,128)][int]$Pool=4,
  [switch]$Single
)
$ErrorActionPreference='Stop'
$root=(Resolve-Path (Join-Path $PSScriptRoot '..')).Path
Set-Location -LiteralPath $root
$Host.UI.RawUI.WindowTitle="OKSP DZ2 - $Mode"
$base=@('-f','compose.yaml','-f','compose.dz2.yaml')
$docker=(Get-Command docker.exe).Source
$prefixLine=Get-Content .env | Where-Object { $_ -match '^APP_PREFIX=[a-z]+_[a-z]+$' } | Select-Object -First 1
if (!$prefixLine) { throw 'Set APP_PREFIX in .env.' }
$prefix=$prefixLine.Split('=')[1]
$runName='dz2-'+$Mode+'-'+[DateTime]::UtcNow.ToString('yyyyMMddTHHmmss')
$run=(New-Item -ItemType Directory -Path (Join-Path (Resolve-Path load/results).Path $runName)).FullName
Set-Content -LiteralPath "load/results/latest-$Mode.txt" -Value $runName -Encoding ascii
function Compose([string[]]$A) {
  & $docker compose @base @A
  if ($LASTEXITCODE -ne 0) { throw "Compose failed: $($A -join ' ')" }
}
function ContainerID([string]$Name) {
  $id=Compose @('ps','-q',$Name) | Select-Object -First 1
  if (!$id) { throw "$Name is not running. Start the DZ 2 Compose stack first." }
  return $id
}
function Snapshot {
  $t=[DateTime]::UtcNow
  $app=@(& $docker exec $script:appID cat /sys/fs/cgroup/cpu.stat /sys/fs/cgroup/memory.current)
  if ($LASTEXITCODE -ne 0) { throw 'Cannot sample app container' }
  $db=@(& $docker exec $script:dbID cat /sys/fs/cgroup/cpu.stat /sys/fs/cgroup/memory.current)
  if ($LASTEXITCODE -ne 0) { throw 'Cannot sample db container' }
  $sql="SELECT count(*), count(*) FILTER (WHERE state='active') FROM pg_stat_activity WHERE datname=current_database() AND backend_type='client backend' AND pid<>pg_backend_pid()"
  $conn= & $docker exec $script:dbID psql -U desk -d $prefix -At -c $sql
  if ($LASTEXITCODE -ne 0) { throw 'Cannot sample pg_stat_activity' }
  $acpu=[double]((($app | Where-Object { $_ -like 'usage_usec *' } | Select-Object -First 1) -split ' ')[1])
  $dcpu=[double]((($db | Where-Object { $_ -like 'usage_usec *' } | Select-Object -First 1) -split ' ')[1])
  $c=$conn.Split('|')
  [pscustomobject]@{At=$t; App=$acpu; DB=$dcpu; AppBytes=[double]$app[-1]; DBBytes=[double]$db[-1]; Total=[int]$c[0]; Active=[int]$c[1]}
}
function Interval($P,$N) {
  $sec=($N.At-$P.At).TotalSeconds
  [pscustomobject]@{
    app_cpu_pct=[Math]::Round(($N.App-$P.App)/($sec*10000),2)
    db_cpu_pct=[Math]::Round(($N.DB-$P.DB)/($sec*10000),2)
    app_mib=[Math]::Round($N.AppBytes/1MB,2)
    db_mib=[Math]::Round($N.DBBytes/1MB,2)
    connections=$N.Total
    active=$N.Active
  }
}
function Wait-Idle {
  $prior=Snapshot
  for ($i=0;$i -lt 18;$i++) {
    Start-Sleep -Milliseconds 1000
    $now=Snapshot
    $r=Interval $prior $now
    if ($r.app_cpu_pct -lt 10 -and $r.db_cpu_pct -lt 10 -and $r.active -eq 0) { return }
    $prior=$now
  }
  throw 'The benchmark stack did not return to idle.'
}
function Invoke-Stage([string]$scenario,[int]$r,[bool]$profile=$false) {
  $file="$scenario-$r"
  if ($Mode -eq 'pool') { $file="pool-$r" }
  $json=Join-Path $run "$file.json"
  $out=Join-Path $run "$file.stdout.txt"
  $err=Join-Path $run "$file.stderr.txt"
  Compose @('run','--rm','--no-deps','-e','RESET=1','--entrypoint','/usr/local/bin/seed','app','work') | Out-Null
  & $docker exec $script:dbID psql -U desk -d $prefix -q -c 'ANALYZE'
  if ($LASTEXITCODE -ne 0) { throw 'ANALYZE failed.' }
  Wait-Idle
  $cmdArgs=$base + @('run','--rm','--no-deps','-e',"LOAD_MODE=$scenario",'-e',"LOAD_RATE=$r",'-e',"LOAD_SECONDS=$Seconds",'-e',"LOAD_RUN=$runName/$file",'dz2')
  Write-Host ("PS> docker compose " + ($cmdArgs -join ' ')) -ForegroundColor Cyan
  $prior=Snapshot
  $resource=[System.Collections.Generic.List[object]]::new()
  $proc=Start-Process -FilePath $docker -ArgumentList (@('compose')+$cmdArgs) -WorkingDirectory $root -WindowStyle Hidden -RedirectStandardOutput $out -RedirectStandardError $err -PassThru
  $activeAt=$null
  $capture=$null
  while (!$proc.HasExited) {
    if (!$activeAt -and (Select-String -Quiet -LiteralPath $err -Pattern 'DZ2_ACTIVE')) {
      $activeAt=[DateTime]::UtcNow
    }
    if ($profile -and $activeAt -and !$capture -and (([DateTime]::UtcNow-$activeAt).TotalSeconds -ge 3)) {
      $dest=Join-Path $run 'cpu.pprof'
      $capture=Start-Process -FilePath (Get-Command curl.exe).Source -ArgumentList @('-fsS','--max-time','28','-o',('"' + $dest + '"'),'http://127.0.0.1:16060/debug/pprof/profile?seconds=20') -WindowStyle Hidden -PassThru
    }
    $now=Snapshot
    if ($activeAt) {
      $rec=Interval $prior $now
      $rec | Add-Member -NotePropertyName seconds -NotePropertyValue ([Math]::Round(($now.At-$activeAt).TotalSeconds,2))
      $rec | Add-Member -NotePropertyName utc -NotePropertyValue $now.At.ToString('o')
      $resource.Add($rec)
    }
    $prior=$now
    Start-Sleep -Milliseconds 950
  }
  $proc.WaitForExit()
  if ($profile) {
    if (!$capture) { throw 'No CPU profile was started' }
    $capture.WaitForExit()
    if ($capture.ExitCode -ne 0 -or !(Test-Path -LiteralPath $dest)) { throw 'Could not capture pprof CPU data' }
  }
  $resource | Export-Csv -NoTypeInformation -Path (Join-Path $run "$file-resources.csv") -Encoding utf8
  if (!(Test-Path -LiteralPath $json)) { Get-Content -LiteralPath $err -Tail 15; throw 'k6 did not produce its report.' }
  if ($proc.ExitCode -notin @(0,99)) { Get-Content -LiteralPath $err -Tail 15; throw "k6 exited with code $($proc.ExitCode)" }
  Get-Content -LiteralPath $out | Where-Object { $_ -match '^DZ2 ' } | ForEach-Object { Write-Host $_ -ForegroundColor Green }
  $result=Get-Content -Raw -LiteralPath $json | ConvertFrom-Json
  if ($null -eq $result.p95 -or $null -eq $result.error_rate) { throw 'k6 returned no latency or error data' }
  $result | Add-Member -NotePropertyName passed -NotePropertyValue ($result.p95 -lt 500 -and $result.error_rate -lt 0.01)
  $result | Add-Member -NotePropertyName resource_samples -NotePropertyValue $resource.Count
  return $result
}
$rows=[System.Collections.Generic.List[object]]::new()
$oldPool=$env:PGPOOL_MAX_CONNS
try {
  Write-Host "ДЗ 2 | $prefix | $runName | revision $(git rev-parse --short HEAD)" -ForegroundColor Green
  if ($Mode -eq 'pool') {
    $env:PGPOOL_MAX_CONNS=[string]$Pool
    Compose @('up','-d','app') | Out-Null
  }
  $script:appID=ContainerID 'app'
  $script:dbID=ContainerID 'db'
  switch ($Mode) {
    'profile' { $rows.Add((Invoke-Stage 'heavy' $Rate $true)) }
    'pool' { $rows.Add((Invoke-Stage 'mixed' $Rate)) }
    default {
      $modes=if ($Mode -eq 'both') { @('mixed','heavy') } else { @($Mode) }
      foreach($scenario in $modes) {
        for ($r=$Rate; $r -le $MaxRate; $r*=2) {
          $row=Invoke-Stage $scenario $r
          $rows.Add($row)
          $rows | Export-Csv -NoTypeInformation -Path (Join-Path $run 'stages.csv') -Encoding utf8
          if ($Single -or !$row.passed) { break }
        }
      }
    }
  }
  $rows | Export-Csv -NoTypeInformation -Path (Join-Path $run 'stages.csv') -Encoding utf8
  Write-Host "RESULTS $run" -ForegroundColor Green
  Set-Content -LiteralPath (Join-Path $run 'done.txt') -Value 'ok' -Encoding ascii
} catch {
  $_ | Out-String | Write-Host -ForegroundColor Red
  Set-Content -LiteralPath (Join-Path $run 'done.txt') -Value $_.Exception.Message -Encoding utf8
  throw
} finally {
  if ($Mode -eq 'pool') {
    $env:PGPOOL_MAX_CONNS=$oldPool
    Compose @('up','-d','app') | Out-Null
  }
}
