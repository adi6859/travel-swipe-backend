# Purpose: Phase 6 (add-waves-and-connections) task 5.1 smoke test against a locally running API.
# Request: "add-waves-and-connections first (nearby's Wave button depends on it), then nearby".
#
# Four users: wave / repeat / wave-back match, accept, private decline as seen by the sender,
# cooldown after expiry, per-recipient quota with cancel, connection list and removal, profile
# viewer relation and mutual connections, and block cleanup of waves and connections.
# Expiry cannot be waited for, so one wave is backdated directly in the throwaway database.
# Uses a throwaway database (travel_swipe_smoke), per-run random secrets held only in this process,
# and fixed test-phone OTPs (non-production only). It never reads .env. Server output is scanned
# for tokens, OTPs, phone numbers and the distinctive wave note.
# Requires PowerShell 7 and the Postgres container from deploy/docker-compose.yml.

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root
$out = Join-Path $PSScriptRoot 'out'
New-Item -ItemType Directory -Force -Path $out | Out-Null
$log = Join-Path $out 'smoke-phase6.log'
$errLog = Join-Path $out 'smoke-phase6.err.log'
$docker = Join-Path $env:LOCALAPPDATA 'Programs\Rancher Desktop\resources\resources\win32\bin\docker.exe'

function New-Secret { -join ((1..32) | ForEach-Object { '{0:x2}' -f [System.Security.Cryptography.RandomNumberGenerator]::GetInt32(256) }) }
function Get-Sha256Hex([string]$s) {
    -join ([System.Security.Cryptography.SHA256]::HashData([System.Text.Encoding]::UTF8.GetBytes($s)) | ForEach-Object { '{0:x2}' -f $_ })
}
function Psql([string]$db, [string[]]$commands) {
    $cmdArgs = $commands | ForEach-Object { '-c'; $_ }
    & $docker compose -f deploy/docker-compose.yml exec -T postgres psql -U travel -d $db -v ON_ERROR_STOP=1 @cmdArgs | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "psql failed on $db" }
}
function PsqlValue([string]$query) {
    $v = & $docker compose -f deploy/docker-compose.yml exec -T postgres psql -U travel -d travel_swipe_smoke -tAc $query
    if ($LASTEXITCODE -ne 0) { throw 'psql query failed' }
    "$v".Trim()
}

$results = [System.Collections.Generic.List[object]]::new()
function Check([string]$name, [bool]$ok, [string]$detail = '') {
    $results.Add([pscustomobject]@{ Check = $name; Result = $(if ($ok) { 'PASS' } else { 'FAIL' }); Detail = $detail })
}

# --- Throwaway database -------------------------------------------------------------------------
Psql postgres @('DROP DATABASE IF EXISTS travel_swipe_smoke WITH (FORCE);', 'CREATE DATABASE travel_swipe_smoke;')

$users = [ordered]@{
    A = @{ phone = '+919999999921'; otp = '411111'; name = 'Asha'; gender = 'female'; dob = '1996-04-12' }
    B = @{ phone = '+919999999922'; otp = '422222'; name = 'Bela'; gender = 'female'; dob = '1994-08-30' }
    C = @{ phone = '+919999999923'; otp = '433333'; name = 'Chirag'; gender = 'male'; dob = '1995-01-05' }
    D = @{ phone = '+919999999924'; otp = '444444'; name = 'Dev'; gender = 'male'; dob = '1992-11-21' }
}
$note = 'smoke-note-' + (New-Secret).Substring(0, 12)

$env:APP_ENV = 'local'
$env:LOG_LEVEL = 'info'
$env:HTTP_ADDR = '127.0.0.1:18080'
$env:DATABASE_URL = 'postgres://travel:travel@localhost:5433/travel_swipe_smoke?sslmode=disable'
$env:AUTH_JWT_SECRET = New-Secret
$env:AUTH_OTP_SECRET = New-Secret
$env:AUTH_TEST_PHONE_OTPS = ($users.Values | ForEach-Object { "$($_.phone):$($_.otp)" }) -join ','
$env:SMS_PROVIDER = 'console'
$env:RATE_LIMIT_ENABLED = 'true'
$env:ADMIN_API_TOKEN_SHA256 = Get-Sha256Hex (New-Secret)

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
    function Wave([string]$from, [string]$to, $body = $null) { Api POST "/api/v1/users/$($ids[$to])/waves" $body $tokens[$from] }
    function Received([string]$who) { @((Api GET '/api/v1/waves/received' $null $tokens[$who]).Body.waves) }
    function Sent([string]$who) { @((Api GET '/api/v1/waves/sent' $null $tokens[$who]).Body.waves) }
    function Friends([string]$who) { @((Api GET '/api/v1/users/me/connections' $null $tokens[$who]).Body.connections | ForEach-Object { $_.traveller.id }) }
    function Viewer([string]$who, [string]$target) { (Api GET "/api/v1/users/$($ids[$target])" $null $tokens[$who]).Body.viewer }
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
    Check 'seeded trip found' ([bool]$trip) "trip=$trip"

    # --- Validation --------------------------------------------------------------------------------
    $self = Wave A A
    $ghost = Api POST "/api/v1/users/$([guid]::NewGuid())/waves" $null $tokens.A
    $long = Wave A B @{ note = ('x' * 141) }
    Check 'self 400, unknown user 404, long note 400' ($self.Status -eq 400 -and $ghost.Status -eq 404 -and $long.Status -eq 400) "$($self.Status) $($ghost.Status) $($long.Status)"

    # --- Wave, repeat, wave back --------------------------------------------------------------------
    $w1 = Wave A B @{ trip_id = $trip; note = $note }
    $w1b = Wave A B
    Check 'wave 201 pending; repeat 200 same wave' ($w1.Status -eq 201 -and $w1.Body.status -eq 'pending' -and $w1b.Status -eq 200 -and $w1b.Body.wave.id -eq $w1.Body.wave.id) "$($w1.Status) $($w1b.Status)"
    $inbox = Received B
    Check 'recipient inbox shows note, trip card and sender' ($inbox.Count -eq 1 -and $inbox[0].note -eq $note -and $inbox[0].trip.id -eq $trip -and $inbox[0].traveller.id -eq $ids.A)
    $vb = Viewer B A; $va = Viewer A B
    Check 'profile relation wave_received / wave_sent' ($vb.connection_status -eq 'wave_received' -and $va.connection_status -eq 'wave_sent') "B->A $($vb.connection_status), A->B $($va.connection_status)"

    $back = Wave B A
    Check 'wave back matches with connection and compatibility' ($back.Status -eq 200 -and $back.Body.status -eq 'matched' -and $back.Body.connection.user_id -eq $ids.A -and $back.Body.compatibility.match_percent -ge 1) "status=$($back.Status)/$($back.Body.status) match=$($back.Body.compatibility.match_percent)%"
    Check 'both see the connection' ((Friends A) -contains $ids.B -and (Friends B) -contains $ids.A -and (Viewer A B).connection_status -eq 'connected')
    $again = Wave A B
    Check 'waving a connection is 409' ($again.Status -eq 409) "status=$($again.Status)"

    # --- Accept ---------------------------------------------------------------------------------------
    $wc = Wave C A
    $notMine = Api POST "/api/v1/waves/$($wc.Body.wave.id)/accept" $null $tokens.B
    $acc = Api POST "/api/v1/waves/$($wc.Body.wave.id)/accept" $null $tokens.A
    $acc2 = Api POST "/api/v1/waves/$($wc.Body.wave.id)/accept" $null $tokens.A
    Check 'accept: stranger 404, recipient 200, again 409' ($notMine.Status -eq 404 -and $acc.Status -eq 200 -and $acc.Body.connection.user_id -eq $ids.C -and $acc2.Status -eq 409) "$($notMine.Status) $($acc.Status) $($acc2.Status)"
    $mutual = (Viewer B C).mutual_connections
    Check 'mutual connections counted (A links B and C)' ($mutual -eq 1) "B->C mutual=$mutual"

    # --- Private decline and cooldown --------------------------------------------------------------
    $wd = Wave D A
    $dec = Api POST "/api/v1/waves/$($wd.Body.wave.id)/decline" $null $tokens.A
    $dec2 = Api POST "/api/v1/waves/$($wd.Body.wave.id)/decline" $null $tokens.A
    Check 'decline 204, repeat 204' ($wd.Status -eq 201 -and $dec.Status -eq 204 -and $dec2.Status -eq 204) "$($wd.Status) $($dec.Status) $($dec2.Status)"
    $dSent = @(Sent D | Where-Object id -eq $wd.Body.wave.id)
    $dRe = Wave D A
    Check 'sender still sees pending (sent list, re-wave, profile)' ($dSent[0].status -eq 'pending' -and $dRe.Status -eq 200 -and $dRe.Body.wave.status -eq 'pending' -and (Viewer D A).connection_status -eq 'wave_sent') "sent=$($dSent[0].status) rewave=$($dRe.Status)/$($dRe.Body.wave.status)"
    Check 'declined wave leaves the recipient inbox' (-not (Received A | Where-Object id -eq $wd.Body.wave.id))

    Psql travel_swipe_smoke @("UPDATE waves SET created_at = now() - interval '15 days', expires_at = now() - interval '1 day' WHERE id = '$($wd.Body.wave.id)';")
    $dExpired = @(Sent D | Where-Object id -eq $wd.Body.wave.id)
    $dCool = Wave D A
    Check 'after expiry sender sees expired; re-wave 429 (cooldown)' ($dExpired[0].status -eq 'expired' -and $dCool.Status -eq 429) "sent=$($dExpired[0].status) rewave=$($dCool.Status)"

    # --- Cancel and per-recipient quota ------------------------------------------------------------
    $codes = @()
    $cancelOk = $true
    for ($n = 1; $n -le 3; $n++) {
        $w = Wave B C
        $codes += $w.Status
        if ($n -eq 1) {
            $foreign = Api DELETE "/api/v1/waves/$($w.Body.wave.id)" $null $tokens.C
            Check 'recipient cannot cancel (404)' ($foreign.Status -eq 404) "status=$($foreign.Status)"
        }
        $c = Api DELETE "/api/v1/waves/$($w.Body.wave.id)" $null $tokens.B
        $c2 = Api DELETE "/api/v1/waves/$($w.Body.wave.id)" $null $tokens.B
        $cancelOk = $cancelOk -and $c.Status -eq 204 -and $c2.Status -eq 204
    }
    Check 'cancel 204 (twice) and inbox emptied' ($cancelOk -and @(Received C).Count -eq 0) "sends=$($codes -join ',')"
    $fourth = Wave B C
    Check 'fourth wave to the same user in 30 days is 429' (($codes -join ',') -eq '201,201,201' -and $fourth.Status -eq 429) "status=$($fourth.Status) code=$($fourth.Body.error.code)"

    # --- Connection search and removal --------------------------------------------------------------
    $search = Api GET '/api/v1/users/me/connections?q=chi' $null $tokens.A
    Check 'connection search by name' ($search.Status -eq 200 -and (@($search.Body.connections | ForEach-Object { $_.traveller.id }) -join ',') -eq $ids.C) "A q=chi -> $(Names @($search.Body.connections | ForEach-Object { $_.traveller.id }))"
    $rm = Api DELETE "/api/v1/users/me/connections/$($ids.C)" $null $tokens.A
    $rm2 = Api DELETE "/api/v1/users/me/connections/$($ids.C)" $null $tokens.A
    Check 'remove connection 204 (twice), gone for both' ($rm.Status -eq 204 -and $rm2.Status -eq 204 -and -not ((Friends C) -contains $ids.A) -and (Viewer C A).connection_status -eq 'none') "C friends=$(Names (Friends C))"

    # --- Block cleanup -------------------------------------------------------------------------------
    $wcb = Wave C B
    $blk = Api POST '/api/v1/users/me/blocks' @{ user_id = $ids.C } $tokens.B
    $hidden = -not (Sent C | Where-Object id -eq $wcb.Body.wave.id) -and @(Received B).Count -eq 0
    $stored = PsqlValue "SELECT status FROM waves WHERE id = '$($wcb.Body.wave.id)';"
    Check 'block cancels pending wave and hides it from both' ($wcb.Status -eq 201 -and $blk.Status -eq 201 -and $hidden -and $stored -eq 'cancelled') "wave=$($wcb.Status) block=$($blk.Status) stored=$stored"
    $blk2 = Api POST '/api/v1/users/me/blocks' @{ user_id = $ids.B } $tokens.A
    $unb = Api DELETE "/api/v1/users/me/blocks/$($ids.B)" $null $tokens.A
    Check 'block ends connection; unblock restores nothing' ($blk2.Status -eq 201 -and $unb.Status -eq 204 -and -not ((Friends A) -contains $ids.B) -and (Viewer A B).connection_status -eq 'none') "A friends=$(Names (Friends A))"
}
finally {
    Stop-Process -Id $server.Id -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 300
}

# --- Log hygiene: no tokens, OTP codes, phone numbers or wave notes -------------------------------
$logText = (Get-Content $log -Raw -ErrorAction SilentlyContinue) + (Get-Content $errLog -Raw -ErrorAction SilentlyContinue)
$needles = @($note, $env:ADMIN_API_TOKEN_SHA256, $env:AUTH_JWT_SECRET, $env:AUTH_OTP_SECRET) + @($tokens.Values) + @($refresh.Values)
$needles += $users.Values | ForEach-Object { $_.phone.Substring(3); $_.otp }
$leaks = @()
foreach ($needle in $needles) {
    if ($needle -and $logText.Contains($needle)) { $leaks += $needle.Substring(0, [Math]::Min(4, $needle.Length)) + '...' }
}
if ($logText -match 'eyJ[A-Za-z0-9_-]{10,}\.') { $leaks += 'jwt-shaped string' }
Check 'logs contain no tokens, OTPs, phones or notes' ($leaks.Count -eq 0) ($(if ($leaks) { $leaks -join ', ' } else { "$((Get-Content $log -ErrorAction SilentlyContinue).Count) log lines scanned" }))

$results | Format-Table -AutoSize -Wrap
$failed = @($results | Where-Object Result -eq 'FAIL').Count
"{0} checks, {1} failed" -f $results.Count, $failed
exit $failed
