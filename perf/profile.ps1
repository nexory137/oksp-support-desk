param(
    [Parameter(Mandatory = $true)]
    [ValidateSet('small', 'work')][string]$Dataset,
    [ValidateRange(20, 2147483647)][int]$Repeats = 30,
    [ValidateRange(1, 2147483647)][int]$Warmup = 5,
    [ValidateSet('all', 'list_tickets', 'read_summary', 'create_ticket', 'add_comment', 'read_ticket', 'take_ticket', 'close_ticket')]
    [string]$Operation = 'all'
)

$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
Set-Location -LiteralPath $root
$Dataset = $Dataset.ToLowerInvariant()
$Operation = $Operation.ToLowerInvariant()
$runID = 'profile-' + $Dataset + '-' + [DateTime]::UtcNow.ToString('yyyyMMddTHHmmss') + '-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
$results = (Resolve-Path (Join-Path $PSScriptRoot 'results')).Path
$folder = (New-Item -ItemType Directory -Path (Join-Path $results $runID)).FullName
$config = @('-f', 'compose.yaml', '-f', 'compose.profile.yaml')
$utf8 = [System.Text.UTF8Encoding]::new($false)

function Invoke-Compose {
    param([string[]]$Arguments)
    & docker compose @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "Docker Compose exited with code $LASTEXITCODE."
    }
}

try {
    Invoke-Compose -Arguments ($config + @('up', '--build', '-d', '--force-recreate', 'db', 'app'))
    try {
        Invoke-Compose -Arguments ($config + @(
            'run', '--rm',
            '-e', 'MODE=profile',
            '-e', "DATASET=$Dataset",
            '-e', "REPEATS=$Repeats",
            '-e', "WARMUP=$Warmup",
            '-e', "PROFILE_RUN_ID=$runID",
            '-e', "PROFILE_OPERATION=$Operation",
            'k6', 'run', '--out', "json=/reports/$runID/k6.ndjson", '/perf/k6.js'
        ))
    } finally {
        $appLog = @(Invoke-Compose -Arguments ($config + @('logs', '--no-log-prefix', '--no-color', 'app')))
        [System.IO.File]::WriteAllLines((Join-Path $folder 'app.log'), [string[]]$appLog, $utf8)
        $pgLog = @(Invoke-Compose -Arguments ($config + @('logs', '--no-log-prefix', '--no-color', 'db')))
        [System.IO.File]::WriteAllLines((Join-Path $folder 'postgres.log'), [string[]]$pgLog, $utf8)
    }
    Invoke-Compose -Arguments ($config + @(
        'run', '--rm', '--no-deps', '--entrypoint', '/usr/local/bin/profile-summary',
        '--volume', "${folder}:/profile", 'app', '/profile'
    ))
} finally {
    # Restore the normal PostgreSQL and application settings while retaining the database volume.
    try {
        Invoke-Compose -Arguments @('-f', 'compose.yaml', 'up', '-d', 'db', 'app')
    } finally {
        Write-Output "Profile files: $folder"
    }
}
