param([int] $StartupTimeoutSeconds = 180)

$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot
$probeDir = Join-Path $repoRoot 'infra/observability/probe'
$composeArgs = @('compose', '--project-name', 'otsoos-observability',
    '--file', (Join-Path $probeDir 'compose.yaml'), '--file', (Join-Path $probeDir 'compose.tracing.yaml'))
$gateway = 'http://127.0.0.1:14000'
$masterHeaders = @{ Authorization = 'Bearer sk-observability-local-fixture' }

& docker @composeArgs up --detach --pull never gateway collector jaeger
if ($LASTEXITCODE -ne 0) { throw 'Could not start the isolated tracing stack' }

$deadline = [DateTime]::UtcNow.AddSeconds($StartupTimeoutSeconds)
while ($true) {
    try {
        $null = Invoke-RestMethod "$gateway/health/readiness" -Headers $masterHeaders -TimeoutSec 4
        break
    } catch {
        if ([DateTime]::UtcNow -ge $deadline) {
            & docker @composeArgs logs --no-color --tail 20 gateway
            throw 'The synthetic LiteLLM gateway did not become ready'
        }
        Start-Sleep -Seconds 2
    }
}

$key = (Invoke-RestMethod "$gateway/key/generate" -Method Post -Headers $masterHeaders `
    -ContentType 'application/json' -Body '{"models":["assistant"]}' -TimeoutSec 10).key
if (!$key) { throw 'LiteLLM did not return a synthetic app key' }

$overrides = @{
    LLM_GATEWAY_URL = "$gateway/v1"
    LLM_GATEWAY_KEY = $key
    OTSOOS_OBSERVABILITY_LOGS = 'true'
    OTEL_EXPORTER_OTLP_TRACES_ENDPOINT = 'http://127.0.0.1:4318/v1/traces'
    OTEL_EXPORTER_OTLP_TRACES_HEADERS = $null
    OTEL_EXPORTER_OTLP_HEADERS = $null
}
$previous = @{}
Push-Location -LiteralPath $repoRoot
try {
    foreach ($name in $overrides.Keys) {
        $previous[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
        [Environment]::SetEnvironmentVariable($name, $overrides[$name], 'Process')
    }
    $output = & go run ./cmd/gateway-check 2>&1
    if ($LASTEXITCODE -ne 0) {
        $output | ForEach-Object { Write-Output ([string] $_) }
        throw 'The synthetic agent tool turn failed'
    }
} finally {
    foreach ($name in $previous.Keys) {
        [Environment]::SetEnvironmentVariable($name, $previous[$name], 'Process')
    }
    Pop-Location
}

$turns = @($output | ForEach-Object {
    $line = [string] $_
    if ($line.StartsWith('{')) { $line | ConvertFrom-Json }
} | Where-Object { $_.event -eq 'turn.run' -and $_.outcome -eq 'ok' })
if ($turns.Count -ne 1 -or $turns[0].trace_id -cnotmatch '^[0-9a-f]{32}$') {
    throw 'Expected a single successful Go turn with a trace ID'
}
$traceId = $turns[0].trace_id
Write-Output "Trace ID: $traceId"
& docker @composeArgs exec -T fixture python /assert_trace.py --trace-id $traceId --jaeger-url http://jaeger:16686 --gateway-operation litellm.request
if ($LASTEXITCODE -ne 0) { throw 'Jaeger trace verification failed' }
Write-Output "Jaeger: http://127.0.0.1:16686/trace/$traceId"
