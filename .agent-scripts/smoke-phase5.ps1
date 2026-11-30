# Purpose: Phase 5 (add-traveller-matching) task 7.1 smoke test against a locally running API.
# Request: "Run the local-stack smoke test (task 6.1), then start Phase 5 add-traveller-matching".
#
# Four users plan the same seeded trip (Kedarkantha, 2026-12-20 departure). Checks visibility
# opt-in/out, reciprocity 403, the women-only gate, blocks hiding both ways, the three-reporter
# pause and its lifting on dismissal, and admin suspension revoking sessions.
# Uses a throwaway database (travel_swipe_smoke), per-run random secrets held only in this process
# (the admin token is random; only its SHA-256 is given to the server), and fixed test-phone OTPs
# (non-production only). It never reads .env. Server output is scanned for leaks.
# Requires PowerShell 7 and the Postgres container from deploy/docker-compose.yml.

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root
$out = Join-Path $PSScriptRoot 'out'
New-Item -ItemType Directory -Force -Path $out | Out-Null
$log = Join-Path $out 'smoke-phase5.log'
$errLog = Join-Path $out 'smoke-phase5.err.log'
$docker = Join-Path $env:LOCALAPPDATA 'Programs\Rancher Desktop\resources\resources\win32\bin\docker.exe'

function New-Secret { -join ((1..32) | ForEach-Object { '{0:x2}' -f [System.Security.Cryptography.RandomNumberGenerator]::GetInt32(256) }) }
function Get-Sha256Hex([string]$s) {
    -join ([System.Security.Cryptography.SHA256]::HashData([System.Text.Encoding]::UTF8.GetBytes($s)) | ForEach-Object { '{0:x2}' -f $_ })
}

$results = [System.Collections.Generic.List[object]]::new()
function Check([string]$name, [bool]$ok, [string]$detail = '') {
    $results.Add([pscustomobject]@{ Check = $name; Result = $(if ($ok) { 'PASS' } else { 'FAIL' }); Detail = $detail })
}

# --- Throwaway database -------------------------------------------------------------------------
& $docker compose -f deploy/docker-compose.yml exec -T postgres psql -U travel -d postgres -v ON_ERROR_STOP=1 `
    -c 'DROP DATABASE IF EXISTS travel_swipe_smoke WITH (FORCE);' -c 'CREATE DATABASE travel_swipe_smoke;' | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'could not create travel_swipe_smoke' }

$users = [ordered]@{
    A = @{ phone = '+919999999911'; otp = '311111'; name = 'Asha'; gender = 'female'; dob = '1996-04-12' }
    B = @{ phone = '+919999999912'; otp = '322222'; name = 'Bela'; gender = 'female'; dob = '1994-08-30' }
    C = @{ phone = '+919999999913'; otp = '333333'; name = 'Chirag'; gender = 'male'; dob = '1995-01-05' }
    D = @{ phone = '+919999999914'; otp = '344444'; name = 'Dev'; gender = 'male'; dob = '1992-11-21' }
}
$adminToken = New-Secret

$env:APP_ENV = 'local'
$env:LOG_LEVEL = 'info'
$env:HTTP_ADDR = '127.0.0.1:18080'
$env:DATABASE_URL = 'postgres://travel:travel@localhost:5433/travel_swipe_smoke?sslmode=disable'
$env:AUTH_JWT_SECRET = New-Secret
$env:AUTH_OTP_SECRET = New-Secret
$env:AUTH_TEST_PHONE_OTPS = ($users.Values | ForEach-Object { "$($_.phone):$($_.otp)" }) -join ','
$env:SMS_PROVIDER = 'console'
$env:RATE_LIMIT_ENABLED = 'true'
$env:ADMIN_API_TOKEN_SHA256 = Get-Sha256Hex $adminToken

go run ./cmd/migrate up 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'migrate failed' }
go run ./cmd/seed
if ($LASTEXITCODE -ne 0) { throw 'seed failed' }
go build -o (Join-Path $out 'api.exe') ./cmd/api
if ($LASTEXITCODE -ne 0) { throw 'build failed' }

$server = Start-Process -FilePath (Join-Path $out 'api.exe') -PassThru -NoNewWindow `
    -RedirectStandardOutput $log -RedirectStandardError $errLog
$base = 'http://127.0.0.1:18080'
$tokens = @{}; $refresh = @{}; $ids = @{}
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
        [pscustomobject]@{ Status = [int]$r.StatusCode; Body = $json; Raw = [string]$r.Content }
    }
    function Admin([string]$method, [string]$path, $body = $null) { Api $method "/admin/v1$path" $body $adminToken }
    function CoIds([string]$who, [string]$query = '') {
        $r = Api GET "/api/v1/trips/$trip/co-travellers$query" $null $tokens[$who]
        [pscustomobject]@{ Status = $r.Status; Total = $r.Body.total; Ids = @($r.Body.co_travellers | ForEach-Object { $_.traveller.id }) }
    }
    function Names([string[]]$list) { ($list | ForEach-Object { $id = $_; ($ids.GetEnumerator() | Where-Object Value -eq $id).Key }) -join ',' }

    # --- Sign in four users and complete their profiles --------------------------------------------
    foreach ($k in $users.Keys) {
        $u = $users[$k]
        $req = Api POST '/api/v1/auth/otp/request' @{ phone = $u.phone }
        if ($req.Status -ne 200 -and $req.Status -ne 202) { throw "otp request $k $($req.Status)" }
        $ver = Api POST '/api/v1/auth/otp/verify' @{ phone = $u.phone; code = $u.otp; device_name = 'smoke' }
        if ($ver.Status -ne 200) { throw "otp verify $k $($ver.Status)" }
        $tokens[$k] = $ver.Body.access_token; $refresh[$k] = $ver.Body.refresh_token
        $me = Api PATCH '/api/v1/users/me' @{ display_name = $u.name; date_of_birth = $u.dob; gender = $u.gender; home_city = 'Pune' } $tokens[$k]
        if ($me.Status -ne 200) { throw "profile $k $($me.Status)" }
        $ids[$k] = $me.Body.id
        $tp = @{ travel_styles = @('backpacker'); interests = @('trekking', 'mountains', 'camping'); languages = @('en', 'hi')
            budget_band = 'budget'; group_size = $null; pace = 'balanced'; smoking = 'never'; drinking = 'sometimes'; diet = $null }
        $p = Api PUT '/api/v1/users/me/travel-profile' $tp $tokens[$k]
        if ($p.Status -ne 200) { throw "travel profile $k $($p.Status)" }
    }
    Check 'four users signed in with complete profiles' ($ids.Count -eq 4)

    $feed = Api GET '/api/v1/feed?limit=30' $null $tokens.A
    $trip = @($feed.Body.trips | Where-Object destination -eq 'Kedarkantha')[0].id
    $detail = Api GET "/api/v1/trips/$trip" $null $tokens.A
    $dep = @($detail.Body.departures | Where-Object start_date -eq '2026-12-20')[0].id
    Check 'seeded trip and departure found' ($trip -and $dep) "trip=$trip dep=$dep"

    # --- Reciprocity and visibility ----------------------------------------------------------------
    $noPlan = CoIds D
    Check 'no visible plan -> co-travellers 403' ($noPlan.Status -eq 403) "status=$($noPlan.Status)"

    $planA = Api PUT "/api/v1/trips/$trip/plan" @{ departure_id = $dep; stage = 'booked'; visible_to_co_travellers = $true } $tokens.A
    $planB = Api PUT "/api/v1/trips/$trip/plan" @{ departure_id = $dep; stage = 'interested'; visible_to_co_travellers = $true } $tokens.B
    $planC = Api PUT "/api/v1/trips/$trip/plan" @{ month = '2026-12'; stage = 'interested'; visible_to_co_travellers = $true } $tokens.C
    $planD = Api PUT "/api/v1/trips/$trip/plan" @{ departure_id = $dep; stage = 'interested'; visible_to_co_travellers = $false } $tokens.D
    Check 'plans saved' (@($planA, $planB, $planC, $planD | Where-Object Status -eq 200).Count -eq 4) "$($planA.Status) $($planB.Status) $($planC.Status) $($planD.Status)"

    $hiddenD = CoIds D
    Check 'hidden plan still cannot browse (403)' ($hiddenD.Status -eq 403) "status=$($hiddenD.Status)"
    $a1 = CoIds A
    Check 'opted-out D is not listed' ($a1.Status -eq 200 -and $a1.Total -eq 2 -and -not ($a1.Ids -contains $ids.D)) "A sees $(Names $a1.Ids) total=$($a1.Total)"
    Check 'same departure ranks before same month' ($a1.Ids[0] -eq $ids.B -and $a1.Ids[1] -eq $ids.C) "order $(Names $a1.Ids)"

    $planD2 = Api PUT "/api/v1/trips/$trip/plan" @{ departure_id = $dep; stage = 'interested'; visible_to_co_travellers = $true } $tokens.D
    $a2 = CoIds A
    Check 'opting in makes D visible' ($planD2.Status -eq 200 -and $a2.Total -eq 3 -and $a2.Ids -contains $ids.D) "A sees $(Names $a2.Ids)"
    $coBody = (Api GET "/api/v1/trips/$trip/co-travellers" $null $tokens.A).Body.co_travellers[0]
    Check 'compatibility shown' ($coBody.compatibility.match_percent -ge 90) "B match=$($coBody.compatibility.match_percent)% reasons=$($coBody.compatibility.reasons -join ',')"

    # --- Women-only gate ---------------------------------------------------------------------------
    $wA = CoIds A '?women_only=true'
    Check 'women-only for a woman lists only women' ($wA.Status -eq 200 -and ($wA.Ids -join ',') -eq $ids.B) "A sees $(Names $wA.Ids)"
    $wC = CoIds C '?women_only=true'
    Check 'women-only for a man is 403' ($wC.Status -eq 403) "status=$($wC.Status)"

    # --- Travel Match and public profile -----------------------------------------------------------
    $m = Api GET '/api/v1/users/me/matches' $null $tokens.A
    $mIds = @($m.Body.matches | ForEach-Object { $_.traveller.id })
    Check 'travel matches list co-planners' ($m.Status -eq 200 -and $mIds.Count -eq 3 -and $m.Body.matches[0].shared_plans.Count -eq 1) "A matches $(Names $mIds)"
    $pub = Api GET "/api/v1/users/$($ids.B)" $null $tokens.A
    $leaky = $pub.Raw.Contains('9999999912') -or $pub.Raw.Contains('phone') -or $pub.Raw.Contains('date_of_birth') -or $pub.Raw.Contains($users.B.dob)
    Check 'public profile has viewer context, no phone/DOB' ($pub.Status -eq 200 -and $pub.Body.viewer.shared_plans.Count -eq 1 -and -not $leaky) "age=$($pub.Body.age) match=$($pub.Body.viewer.compatibility.match_percent)%"

    # --- Blocks hide both ways ---------------------------------------------------------------------
    $blk = Api POST '/api/v1/users/me/blocks' @{ user_id = $ids.C } $tokens.A
    $aB = CoIds A; $cB = CoIds C
    $cProfile = Api GET "/api/v1/users/$($ids.A)" $null $tokens.C
    Check 'block hides C from A' ($blk.Status -eq 201 -and -not ($aB.Ids -contains $ids.C)) "A sees $(Names $aB.Ids)"
    Check 'block hides A from C (and profile 404)' (-not ($cB.Ids -contains $ids.A) -and $cProfile.Status -eq 404) "C sees $(Names $cB.Ids); profile=$($cProfile.Status)"
    $unb = Api DELETE "/api/v1/users/me/blocks/$($ids.C)" $null $tokens.A
    Check 'unblock restores' ($unb.Status -eq 204 -and ((CoIds A).Ids -contains $ids.C))

    # --- Three reporters pause D; dismissal restores -----------------------------------------------
    $r1 = Api POST '/api/v1/reports' @{ target_type = 'user'; target_id = $ids.D; reason = 'spam' } $tokens.A
    $r1b = Api POST '/api/v1/reports' @{ target_type = 'user'; target_id = $ids.D; reason = 'spam' } $tokens.A
    Check 'duplicate report returns existing (200)' ($r1.Status -eq 201 -and $r1b.Status -eq 200 -and $r1b.Body.id -eq $r1.Body.id)
    $r2 = Api POST '/api/v1/reports' @{ target_type = 'user'; target_id = $ids.D; reason = 'fake_profile' } $tokens.B
    Check 'two reporters do not pause' ((CoIds A).Ids -contains $ids.D)
    $r3 = Api POST '/api/v1/reports' @{ target_type = 'user'; target_id = $ids.D; reason = 'harassment'; details = 'smoke test' } $tokens.C
    $paused = CoIds A
    Check 'third reporter pauses D' ($r2.Status -eq 201 -and $r3.Status -eq 201 -and -not ($paused.Ids -contains $ids.D)) "A sees $(Names $paused.Ids)"
    $dStill = CoIds D
    Check 'paused D can still browse' ($dStill.Status -eq 200 -and $dStill.Total -eq 3) "D sees $(Names $dStill.Ids)"

    Check 'admin without token 401' ((Api GET '/admin/v1/reports').Status -eq 401)
    $queue = Admin GET '/reports?status=open'
    $forD = @($queue.Body.reports | Where-Object target_user_id -eq $ids.D)
    Check 'admin queue shows 3 open reports for D' ($queue.Status -eq 200 -and $forD.Count -eq 3 -and $forD[0].target_open_reports -eq 3)
    $dis = Admin POST "/reports/$($r3.Body.id)/resolve" @{ action = 'dismiss'; note = 'smoke' }
    $again = Admin POST "/reports/$($r3.Body.id)/resolve" @{ action = 'dismiss' }
    Check 'dismiss lifts the pause' ($dis.Status -eq 200 -and ((CoIds A).Ids -contains $ids.D)) "resolve=$($dis.Status)"
    Check 'resolving twice is 409' ($again.Status -eq 409) "status=$($again.Status)"

    # --- Suspension revokes sessions ---------------------------------------------------------------
    $sus = Admin POST "/users/$($ids.D)/suspend" @{ reason = 'smoke test' }
    $dMe = Api GET '/api/v1/users/me' $null $tokens.D
    $dRef = Api POST '/api/v1/auth/refresh' @{ refresh_token = $refresh.D }
    Check 'suspension rejects access token' ($sus.Status -eq 200 -and $dMe.Status -in 401, 403) "suspend=$($sus.Status) me=$($dMe.Status)"
    Check 'suspension revokes refresh token' ($dRef.Status -in 401, 403) "refresh=$($dRef.Status)"
    Check 'suspended D is hidden' (-not ((CoIds A).Ids -contains $ids.D))
    $uns = Admin POST "/users/$($ids.D)/unsuspend"
    Check 'unsuspend restores visibility' ($uns.Status -eq 200 -and ((CoIds A).Ids -contains $ids.D)) "unsuspend=$($uns.Status)"
}
finally {
    Stop-Process -Id $server.Id -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 300
}

# --- Log hygiene: no tokens, OTP codes or phone numbers ------------------------------------------
$logText = (Get-Content $log -Raw -ErrorAction SilentlyContinue) + (Get-Content $errLog -Raw -ErrorAction SilentlyContinue)
$needles = @($adminToken, $env:ADMIN_API_TOKEN_SHA256, $env:AUTH_JWT_SECRET, $env:AUTH_OTP_SECRET) + @($tokens.Values) + @($refresh.Values)
$needles += $users.Values | ForEach-Object { $_.phone.Substring(3); $_.otp }
$leaks = @()
foreach ($needle in $needles) {
    if ($needle -and $logText.Contains($needle)) { $leaks += $needle.Substring(0, [Math]::Min(4, $needle.Length)) + '...' }
}
if ($logText -match 'eyJ[A-Za-z0-9_-]{10,}\.') { $leaks += 'jwt-shaped string' }
Check 'logs contain no tokens, OTPs or phones' ($leaks.Count -eq 0) ($(if ($leaks) { $leaks -join ', ' } else { "$((Get-Content $log -ErrorAction SilentlyContinue).Count) log lines scanned" }))

$results | Format-Table -AutoSize -Wrap
$failed = @($results | Where-Object Result -eq 'FAIL').Count
"{0} checks, {1} failed" -f $results.Count, $failed
exit $failed
