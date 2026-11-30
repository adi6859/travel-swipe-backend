# Purpose: add-nearby-travellers task 4.1 smoke test against a locally running API.
# Request: "ok run it" (run the nearby smoke test after milestone 3).
#
# Four users at known points north of Sankri: A (caller) at 0 km, B at 1 km (within_5km),
# C at 4 km (nearby_only) and D at 8 km (hidden). Checks reciprocity, location_required, the
# location update limit, radius chips, reach limits, hidden distance, the same-trip and trip
# filters, map pins (fuzzed, stable, hidden users excluded) and block exclusion.
# Uses a throwaway database (travel_swipe_smoke), per-run random secrets held only in this process,
# and fixed test-phone OTPs (non-production only). It never reads .env. Server output and
# responses are scanned for the reported coordinates, phone numbers, OTPs and tokens.
# Requires PowerShell 7 and the Postgres container from deploy/docker-compose.yml.

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root
$out = Join-Path $PSScriptRoot 'out'
New-Item -ItemType Directory -Force -Path $out | Out-Null
$log = Join-Path $out 'smoke-phase7.log'
$errLog = Join-Path $out 'smoke-phase7.err.log'
$docker = Join-Path $env:LOCALAPPDATA 'Programs\Rancher Desktop\resources\resources\win32\bin\docker.exe'

function New-Secret { -join ((1..32) | ForEach-Object { '{0:x2}' -f [System.Security.Cryptography.RandomNumberGenerator]::GetInt32(256) }) }
function Get-Sha256Hex([string]$s) {
    -join ([System.Security.Cryptography.SHA256]::HashData([System.Text.Encoding]::UTF8.GetBytes($s)) | ForEach-Object { '{0:x2}' -f $_ })
}
function Get-Km([double]$lat1, [double]$lng1, [double]$lat2, [double]$lng2) {
    $r = 6371.0088; $toRad = [math]::PI / 180
    $dLat = ($lat2 - $lat1) * $toRad; $dLng = ($lng2 - $lng1) * $toRad
    $a = [math]::Pow([math]::Sin($dLat / 2), 2) + [math]::Cos($lat1 * $toRad) * [math]::Cos($lat2 * $toRad) * [math]::Pow([math]::Sin($dLng / 2), 2)
    2 * $r * [math]::Asin([math]::Sqrt($a))
}

$results = [System.Collections.Generic.List[object]]::new()
function Check([string]$name, [bool]$ok, [string]$detail = '') {
    $results.Add([pscustomobject]@{ Check = $name; Result = $(if ($ok) { 'PASS' } else { 'FAIL' }); Detail = $detail })
}

# --- Throwaway database -------------------------------------------------------------------------
& $docker compose -f deploy/docker-compose.yml exec -T postgres psql -U travel -d postgres -v ON_ERROR_STOP=1 `
    -c 'DROP DATABASE IF EXISTS travel_swipe_smoke WITH (FORCE);' -c 'CREATE DATABASE travel_swipe_smoke;' | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'could not create travel_swipe_smoke' }

$lng = 78.184712
$users = [ordered]@{
    A = @{ phone = '+919999999931'; otp = '511111'; name = 'Asha'; gender = 'female'; dob = '1996-04-12'; lat = 31.076123; vis = 'within_5km' }
    B = @{ phone = '+919999999932'; otp = '522222'; name = 'Bela'; gender = 'female'; dob = '1994-08-30'; lat = 31.085116; vis = 'within_5km' }
    C = @{ phone = '+919999999933'; otp = '533333'; name = 'Chirag'; gender = 'male'; dob = '1995-01-05'; lat = 31.112096; vis = 'nearby_only' }
    D = @{ phone = '+919999999934'; otp = '544444'; name = 'Dev'; gender = 'male'; dob = '1992-11-21'; lat = 31.148069; vis = 'hidden' }
}

$env:APP_ENV = 'local'
$env:LOG_LEVEL = 'info'
$env:HTTP_ADDR = '127.0.0.1:18080'
$env:DATABASE_URL = 'postgres://travel:travel@localhost:5433/travel_swipe_smoke?sslmode=disable'
$env:AUTH_JWT_SECRET = New-Secret
$env:AUTH_OTP_SECRET = New-Secret
$env:NEARBY_PIN_SECRET = New-Secret
$env:AUTH_TEST_PHONE_OTPS = ($users.Values | ForEach-Object { "$($_.phone):$($_.otp)" }) -join ','
$env:SMS_PROVIDER = 'console'
$env:RATE_LIMIT_ENABLED = 'true'
$env:ADMIN_API_TOKEN_SHA256 = Get-Sha256Hex (New-Secret)

go run ./cmd/migrate up 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'migrate failed' }
go run ./cmd/seed | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'seed failed' }
go build -o (Join-Path $out 'api.exe') ./cmd/api
if ($LASTEXITCODE -ne 0) { throw 'build failed' }

$server = Start-Process -FilePath (Join-Path $out 'api.exe') -PassThru -NoNewWindow `
    -RedirectStandardOutput $log -RedirectStandardError $errLog
$base = 'http://127.0.0.1:18080'
$tokens = @{}; $refresh = @{}; $ids = @{}
$responses = [System.Text.StringBuilder]::new()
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
        if ($path -notlike '/api/v1/auth/*') { [void]$responses.Append([string]$r.Content) }
        [pscustomobject]@{ Status = [int]$r.StatusCode; Body = $json; Raw = [string]$r.Content; Headers = $r.Headers }
    }
    function Near([string]$who, [string]$query = '') {
        $r = Api GET "/api/v1/nearby$query" $null $tokens[$who]
        [pscustomobject]@{ Status = $r.Status; Total = $r.Body.total; Items = @($r.Body.travellers); Ids = @($r.Body.travellers | ForEach-Object { $_.traveller.id }); Body = $r.Body }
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
        $me = Api PATCH '/api/v1/users/me' @{ display_name = $u.name; date_of_birth = $u.dob; gender = $u.gender; home_city = 'Dehradun' } $tokens[$k]
        if ($me.Status -ne 200) { throw "profile $k $($me.Status)" }
        $ids[$k] = $me.Body.id
        $tp = @{ travel_styles = @('backpacker'); interests = @('trekking', 'mountains', 'camping'); languages = @('en', 'hi')
            budget_band = 'budget'; group_size = $null; pace = 'balanced'; smoking = 'never'; drinking = 'sometimes'; diet = $null }
        $p = Api PUT '/api/v1/users/me/travel-profile' $tp $tokens[$k]
        if ($p.Status -ne 200) { throw "travel profile $k $($p.Status)" }
    }
    Check 'four users signed in with complete profiles' ($ids.Count -eq 4)

    # --- Reciprocity, settings and location --------------------------------------------------------
    $off = Near A
    Check 'not discoverable -> nearby 403' ($off.Status -eq 403) "status=$($off.Status)"
    $defaults = Api GET '/api/v1/users/me/nearby-settings' $null $tokens.A
    Check 'settings default to off / nearby_only' ($defaults.Body.discoverable -eq $false -and $defaults.Body.distance_visibility -eq 'nearby_only')
    foreach ($k in $users.Keys) {
        $s = Api PATCH '/api/v1/users/me/nearby-settings' @{ discoverable = $true; distance_visibility = $users[$k].vis } $tokens[$k]
        if ($s.Status -ne 200) { throw "settings $k $($s.Status)" }
    }
    $noLoc = Api GET '/api/v1/nearby' $null $tokens.A
    Check 'discoverable without location -> 409 location_required' ($noLoc.Status -eq 409 -and $noLoc.Body.error.details.reason -eq 'location_required') "status=$($noLoc.Status)"

    $locCodes = foreach ($k in $users.Keys) { (Api PUT '/api/v1/users/me/location' @{ latitude = $users[$k].lat; longitude = $lng } $tokens[$k]).Status }
    Check 'locations accepted (204)' (($locCodes | Where-Object { $_ -eq 204 }).Count -eq 4) ($locCodes -join ',')
    $again = Api PUT '/api/v1/users/me/location' @{ latitude = $users.A.lat; longitude = $lng } $tokens.A
    Check 'second update within a minute -> 429' ($again.Status -eq 429 -and $again.Headers['Retry-After']) "status=$($again.Status)"

    # --- Radius chips, reach and hidden distance ---------------------------------------------------
    $r5 = Near A '?radius_km=5'
    $bDist = $r5.Items[0].distance_km
    Check '5 km: B only (C is nearby_only at 4 km)' ($r5.Status -eq 200 -and ($r5.Ids -join ',') -eq $ids.B -and $r5.Total -eq 1) "A sees $(Names $r5.Ids); B at $bDist km"
    Check 'B distance is whole km between cell centres' ($bDist -ge 1 -and $bDist -le 2) "distance_km=$bDist"
    $r10 = Near A '?radius_km=10'
    Check '10 km: B then hidden D (D reaches 20 km)' (($r10.Ids -join ',') -eq "$($ids.B),$($ids.D)") "A sees $(Names $r10.Ids)"
    Check 'hidden D has null distance' ($null -eq $r10.Items[1].distance_km)
    $r2 = Near A '?radius_km=2'
    Check '2 km: B only' (($r2.Ids -join ',') -eq $ids.B) "A sees $(Names $r2.Ids)"
    $c5 = Near C '?radius_km=5'
    Check 'C (4 km away) sees A and B within their 5 km reach' ($c5.Ids -contains $ids.A -and $c5.Ids -contains $ids.B) "C sees $(Names $c5.Ids)"
    $bad = Api GET '/api/v1/nearby?radius_km=3' $null $tokens.A
    Check 'radius_km=3 -> 400' ($bad.Status -eq 400 -and $bad.Body.error.details.radius_km) "status=$($bad.Status)"

    # --- Same-trip and trip filters ----------------------------------------------------------------
    $feed = Api GET '/api/v1/feed?limit=30' $null $tokens.A
    $trip = @($feed.Body.trips | Where-Object destination -eq 'Kedarkantha')[0].id
    $dep = @((Api GET "/api/v1/trips/$trip" $null $tokens.A).Body.departures | Where-Object start_date -eq '2026-12-20')[0].id
    foreach ($k in 'A', 'B') {
        $p = Api PUT "/api/v1/trips/$trip/plan" @{ departure_id = $dep; stage = 'interested'; visible_to_co_travellers = $true } $tokens[$k]
        if ($p.Status -ne 200) { throw "plan $k $($p.Status)" }
    }
    $same = Near A '?radius_km=20&filter=same_trips'
    Check 'same_trips: only B' (($same.Ids -join ',') -eq $ids.B) "A sees $(Names $same.Ids)"
    Check 'common_trips shows Kedarkantha' ($same.Items[0].common_trips[0].destination -eq 'Kedarkantha')
    $onTrip = Near C "?radius_km=20&trip_id=$trip"
    Check 'trip_id filter from C (no plan of its own): A and B' ((@($onTrip.Ids | Sort-Object) -join ',') -eq (@($ids.A, $ids.B | Sort-Object) -join ',') -and $onTrip.Total -eq 2) "C sees $(Names $onTrip.Ids)"
    $dTrip = Near D "?radius_km=20&trip_id=$trip"
    Check 'D at 8 km is outside A and B reach (within_5km)' ($dTrip.Status -eq 200 -and $dTrip.Total -eq 0) "D sees $(Names $dTrip.Ids)"

    # --- Map pins ----------------------------------------------------------------------------------
    $m1 = Api GET '/api/v1/nearby/map?radius_km=20' $null $tokens.A
    $pin = @($m1.Body.pins)[0]
    $pinKm = Get-Km $users.B.lat $lng $pin.latitude $pin.longitude
    Check 'map: B only, hidden D excluded' ($m1.Status -eq 200 -and $m1.Body.total -eq 1 -and $pin.user_id -eq $ids.B) "total=$($m1.Body.total)"
    Check 'pin is fuzzed, not the reported point' ($pin.latitude -ne $users.B.lat -and $pinKm -gt 0 -and $pinKm -lt 1.1) ("{0:N2} km from B's reported point" -f $pinKm)
    $m2 = Api GET '/api/v1/nearby/map?radius_km=20' $null $tokens.A
    $pin2 = @($m2.Body.pins)[0]
    Check 'pin stable on reload' ($pin2.latitude -eq $pin.latitude -and $pin2.longitude -eq $pin.longitude)

    # --- Block exclusion ---------------------------------------------------------------------------
    $blk = Api POST '/api/v1/users/me/blocks' @{ user_id = $ids.A } $tokens.B
    $aAfter = Near A '?radius_km=20'
    $bAfter = Near B '?radius_km=20'
    $mAfter = Api GET '/api/v1/nearby/map?radius_km=20' $null $tokens.A
    Check 'block hides both ways in list, total and map' ($blk.Status -eq 201 -and -not ($aAfter.Ids -contains $ids.B) -and -not ($bAfter.Ids -contains $ids.A) -and $mAfter.Body.total -eq 0) "A sees $(Names $aAfter.Ids); B sees $(Names $bAfter.Ids); map total=$($mAfter.Body.total)"

    # --- Clearing location -------------------------------------------------------------------------
    $clr = Api DELETE '/api/v1/users/me/location' $null $tokens.C
    $cGone = Near C
    Check 'cleared location -> C gets 409 and vanishes' ($clr.Status -eq 204 -and $cGone.Status -eq 409 -and -not ((Near D '?radius_km=20').Ids -contains $ids.C))
}
finally {
    Stop-Process -Id $server.Id -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 300
}

# --- Hygiene: no coordinates in logs or responses; no tokens, OTPs or phones in logs --------------
$coords = @($users.Values | ForEach-Object { ([string]$_.lat) }) + @([string]$lng)
$respText = $responses.ToString()
$inResponses = @($coords | Where-Object { $respText.Contains($_) })
Check 'responses never echo reported coordinates' ($inResponses.Count -eq 0) ($inResponses -join ', ')

$logText = (Get-Content $log -Raw -ErrorAction SilentlyContinue) + (Get-Content $errLog -Raw -ErrorAction SilentlyContinue)
$needles = $coords + @($env:NEARBY_PIN_SECRET, $env:AUTH_JWT_SECRET, $env:AUTH_OTP_SECRET) + @($tokens.Values) + @($refresh.Values)
$needles += $users.Values | ForEach-Object { $_.phone.Substring(3); $_.otp }
$leaks = @()
foreach ($needle in $needles) {
    if ($needle -and $logText.Contains($needle)) { $leaks += $needle.Substring(0, [Math]::Min(4, $needle.Length)) + '...' }
}
if ($logText -match 'eyJ[A-Za-z0-9_-]{10,}\.') { $leaks += 'jwt-shaped string' }
Check 'logs contain no coordinates, tokens, OTPs or phones' ($leaks.Count -eq 0) ($(if ($leaks) { $leaks -join ', ' } else { "$((Get-Content $log -ErrorAction SilentlyContinue).Count) log lines scanned" }))

$results | Format-Table -AutoSize -Wrap
$failed = @($results | Where-Object Result -eq 'FAIL').Count
"{0} checks, {1} failed" -f $results.Count, $failed
exit $failed
