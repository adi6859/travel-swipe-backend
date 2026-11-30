# Purpose: Phase 4 (add-trip-discovery) task 6.1 smoke test against a locally running API.
# Request: "Run the local-stack smoke test (task 6.1), then start Phase 5 add-traveller-matching".
#
# Uses a throwaway database (travel_swipe_smoke) on the dev Postgres container, per-run random
# secrets held only in this process, and fixed test-phone OTPs (non-production only). It never
# reads .env. Server output goes to .agent-scripts/out/smoke-phase4.log and is scanned for leaks.
# Requires PowerShell 7 and the Postgres container from deploy/docker-compose.yml.

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root
$out = Join-Path $PSScriptRoot 'out'
New-Item -ItemType Directory -Force -Path $out | Out-Null
$log = Join-Path $out 'smoke-phase4.log'
$errLog = Join-Path $out 'smoke-phase4.err.log'
$docker = Join-Path $env:LOCALAPPDATA 'Programs\Rancher Desktop\resources\resources\win32\bin\docker.exe'

function New-Secret { -join ((1..32) | ForEach-Object { '{0:x2}' -f [System.Security.Cryptography.RandomNumberGenerator]::GetInt32(256) }) }

$results = [System.Collections.Generic.List[object]]::new()
function Check([string]$name, [bool]$ok, [string]$detail = '') {
    $results.Add([pscustomobject]@{ Check = $name; Result = $(if ($ok) { 'PASS' } else { 'FAIL' }); Detail = $detail })
}

# --- Throwaway database -------------------------------------------------------------------------
& $docker compose -f deploy/docker-compose.yml exec -T postgres psql -U travel -d postgres -v ON_ERROR_STOP=1 `
    -c 'DROP DATABASE IF EXISTS travel_swipe_smoke WITH (FORCE);' -c 'CREATE DATABASE travel_swipe_smoke;' | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'could not create travel_swipe_smoke' }

$phoneA = '+919999999901'; $phoneB = '+919999999902'
$env:APP_ENV = 'local'
$env:LOG_LEVEL = 'info'
$env:HTTP_ADDR = '127.0.0.1:18080'
$env:DATABASE_URL = 'postgres://travel:travel@localhost:5433/travel_swipe_smoke?sslmode=disable'
$env:AUTH_JWT_SECRET = New-Secret
$env:AUTH_OTP_SECRET = New-Secret
$env:AUTH_TEST_PHONE_OTPS = "${phoneA}:111111,${phoneB}:222222"
$env:SMS_PROVIDER = 'console'
$env:RATE_LIMIT_ENABLED = 'true'
$env:ADMIN_API_TOKEN_SHA256 = ''

go run ./cmd/migrate up 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'migrate failed' }
go run ./cmd/seed
if ($LASTEXITCODE -ne 0) { throw 'seed failed' }
go build -o (Join-Path $out 'api.exe') ./cmd/api
if ($LASTEXITCODE -ne 0) { throw 'build failed' }

$server = Start-Process -FilePath (Join-Path $out 'api.exe') -PassThru -NoNewWindow `
    -RedirectStandardOutput $log -RedirectStandardError $errLog
$base = 'http://127.0.0.1:18080'
try {
    $up = $false
    for ($i = 0; $i -lt 50 -and -not $up; $i++) {
        try { $up = (Invoke-WebRequest "$base/readyz" -SkipHttpErrorCheck).StatusCode -eq 200 } catch { Start-Sleep -Milliseconds 200 }
    }
    if (-not $up) { throw 'server did not become ready' }

    function Api([string]$method, [string]$path, $body = $null, [string]$token = '') {
        $headers = @{}
        if ($token) { $headers.Authorization = "Bearer $token" }
        $params = @{ Method = $method; Uri = "$base$path"; Headers = $headers; SkipHttpErrorCheck = $true; ContentType = 'application/json' }
        if ($null -ne $body) { $params.Body = ($body | ConvertTo-Json -Depth 5 -Compress) }
        $r = Invoke-WebRequest @params
        $json = if ($r.Content) { $r.Content | ConvertFrom-Json } else { $null }
        [pscustomobject]@{ Status = [int]$r.StatusCode; Body = $json }
    }

    function Login([string]$phone, [string]$code) {
        $req = Api POST '/api/v1/auth/otp/request' @{ phone = $phone }
        if ($req.Status -ne 200 -and $req.Status -ne 202) { throw "otp request $($req.Status)" }
        $ver = Api POST '/api/v1/auth/otp/verify' @{ phone = $phone; code = $code; device_name = 'smoke' }
        if ($ver.Status -ne 200) { throw "otp verify $($ver.Status)" }
        $ver.Body.access_token
    }
    $tokA = Login $phoneA '111111'
    $tokB = Login $phoneB '222222'

    $profileA = @{ travel_styles = @('backpacker'); interests = @('trekking', 'mountains', 'camping'); languages = @('en')
        budget_band = 'budget'; group_size = $null; pace = $null; smoking = $null; drinking = $null; diet = $null }
    $profileB = @{ travel_styles = @('comfort'); interests = @('beaches', 'local_culture'); languages = @('en')
        budget_band = 'luxury'; group_size = $null; pace = $null; smoking = $null; drinking = $null; diet = $null }
    $pa = Api PUT '/api/v1/users/me/travel-profile' $profileA $tokA
    $pb = Api PUT '/api/v1/users/me/travel-profile' $profileB $tokB
    Check 'profiles saved' ($pa.Status -eq 200 -and $pb.Status -eq 200) "A=$($pa.Status) B=$($pb.Status)"

    # 1. Different profiles get different first pages.
    $feedA = Api GET '/api/v1/feed?limit=5' $null $tokA
    $feedB = Api GET '/api/v1/feed?limit=5' $null $tokB
    $destA = @($feedA.Body.trips | ForEach-Object destination)
    $destB = @($feedB.Body.trips | ForEach-Object destination)
    Check 'feed 200 personalized' ($feedA.Status -eq 200 -and $feedA.Body.mode -eq 'personalized' -and $feedB.Body.mode -eq 'personalized')
    Check 'different first pages' (($destA -join '|') -ne ($destB -join '|')) "A: $($destA -join ', ') / B: $($destB -join ', ')"
    Check 'B leads with beaches' ($destB[0] -eq 'Gokarna') "B first: $($destB[0]) $($feedB.Body.trips[0].match.match_percent)%"
    Check 'match percent shown' ($null -ne $feedA.Body.trips[0].match.match_percent) "A first: $($destA[0]) $($feedA.Body.trips[0].match.match_percent)% reasons=$($feedA.Body.trips[0].match.reasons -join ',')"

    # 2. Skip / maybe / interested / unsave flows.
    $t = @($feedA.Body.trips)
    $sI = Api POST "/api/v1/trips/$($t[0].id)/swipe" @{ action = 'interested' } $tokA
    $sM = Api POST "/api/v1/trips/$($t[1].id)/swipe" @{ action = 'maybe' } $tokA
    $sS = Api POST "/api/v1/trips/$($t[2].id)/swipe" @{ action = 'skip' } $tokA
    Check 'interested saves and marks' ($sI.Status -eq 200 -and $sI.Body.saved -and $sI.Body.interested)
    Check 'maybe saves only' ($sM.Status -eq 200 -and $sM.Body.saved -and -not $sM.Body.interested)
    Check 'skip does not save' ($sS.Status -eq 200 -and -not $sS.Body.saved)

    $dA = Api GET "/api/v1/trips/$($t[0].id)" $null $tokA
    $dB = Api GET "/api/v1/trips/$($t[0].id)" $null $tokB
    Check 'detail flags per caller' ($dA.Body.saved -and $dA.Body.interested -and -not $dB.Body.saved -and -not $dB.Body.interested)
    Check 'interested_count visible to others' ($dB.Body.interested_count -eq 1) "count=$($dB.Body.interested_count)"

    $saved = Api GET '/api/v1/users/me/saved-trips' $null $tokA
    $savedIds = @($saved.Body.trips | ForEach-Object id)
    Check 'saved list has maybe + interested' ($saved.Status -eq 200 -and $savedIds.Count -eq 2 -and $savedIds -contains $t[0].id -and $savedIds -contains $t[1].id)

    $feedA2 = Api GET '/api/v1/feed?limit=30' $null $tokA
    $ids2 = @($feedA2.Body.trips | ForEach-Object id)
    Check 'swiped trips leave the feed' (-not ($ids2 -contains $t[0].id) -and -not ($ids2 -contains $t[1].id) -and -not ($ids2 -contains $t[2].id))

    $un = Api DELETE "/api/v1/users/me/saved-trips/$($t[1].id)" $null $tokA
    $feedA3 = Api GET '/api/v1/feed?limit=30' $null $tokA
    Check 'unsave returns trip to feed' ($un.Status -eq 204 -and (@($feedA3.Body.trips | ForEach-Object id) -contains $t[1].id))

    # 3. Travel DNA changes after enough positive swipes.
    $dnaBefore = Api GET '/api/v1/users/me/travel-dna' $null $tokB
    $beforeMap = @{}; $dnaBefore.Body.dimensions | ForEach-Object { $beforeMap[$_.key] = $_.score }
    $treks = @((Api GET '/api/v1/feed?limit=30' $null $tokB).Body.trips | Where-Object { $_.interests -contains 'trekking' } | Select-Object -First 6)
    foreach ($trip in $treks) { Api POST "/api/v1/trips/$($trip.id)/swipe" @{ action = 'interested' } $tokB | Out-Null }
    $dnaAfter = Api GET '/api/v1/users/me/travel-dna' $null $tokB
    $afterMap = @{}; $dnaAfter.Body.dimensions | ForEach-Object { $afterMap[$_.key] = $_.score }
    Check 'travel DNA uses behaviour after swipes' ($dnaBefore.Body.based_on_swipes -eq 0 -and $dnaAfter.Body.based_on_swipes -ge 5) "based_on_swipes $($dnaBefore.Body.based_on_swipes) -> $($dnaAfter.Body.based_on_swipes)"
    Check 'adventure rises for B' ($afterMap['adventure'] -gt $beforeMap['adventure']) "adventure $($beforeMap['adventure']) -> $($afterMap['adventure'])"

    # 4. Errors.
    Check 'unknown action 400' ((Api POST "/api/v1/trips/$($t[0].id)/swipe" @{ action = 'like' } $tokA).Status -eq 400)
    Check 'no token 401' ((Api GET '/api/v1/feed').Status -eq 401)
}
finally {
    Stop-Process -Id $server.Id -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 300
}

# --- Log hygiene: no tokens, OTP codes or phone numbers ------------------------------------------
$logText = (Get-Content $log -Raw -ErrorAction SilentlyContinue) + (Get-Content $errLog -Raw -ErrorAction SilentlyContinue)
$leaks = @()
foreach ($needle in @($tokA, $tokB, $env:AUTH_JWT_SECRET, $env:AUTH_OTP_SECRET, '9999999901', '9999999902', '111111', '222222')) {
    if ($needle -and $logText.Contains($needle)) { $leaks += $needle.Substring(0, [Math]::Min(4, $needle.Length)) + '...' }
}
if ($logText -match 'eyJ[A-Za-z0-9_-]{10,}\.') { $leaks += 'jwt-shaped string' }
Check 'logs contain no tokens, OTPs or phones' ($leaks.Count -eq 0) ($(if ($leaks) { $leaks -join ', ' } else { "$((Get-Content $log -ErrorAction SilentlyContinue).Count) log lines scanned" }))

$results | Format-Table -AutoSize -Wrap
$failed = @($results | Where-Object Result -eq 'FAIL').Count
"{0} checks, {1} failed" -f $results.Count, $failed
exit $failed
