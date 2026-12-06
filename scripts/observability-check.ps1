# Runs the pinned gateway on an isolated network with a synthetic upstream.
param([int] $StartupTimeoutSeconds = 180)

$probeDir = Join-Path $PSScriptRoot '../infra/observability/probe'
$probeProject = 'otsoos-observability-probe-' + [Guid]::NewGuid().ToString('N').Substring(0, 8)
$probeCompose = @('compose', '--project-name', $probeProject, '--file', 'compose.yaml')
$probeSelect = @'
SELECT request_id, metadata->>'litellm_call_id' AS gateway_call_id,
       metadata->'spend_logs_metadata'->>'model_call_id' AS client_call_id,
       prompt_tokens, completion_tokens, spend
FROM "LiteLLM_SpendLogs" ORDER BY "startTime";
'@
$probeCount = @'
SELECT count(*) FROM "LiteLLM_SpendLogs"
WHERE metadata->>'litellm_call_id' = metadata->'spend_logs_metadata'->>'model_call_id';
'@
Push-Location -LiteralPath $probeDir
try {
    & docker @probeCompose up --detach --pull never
    if ($LASTEXITCODE -ne 0) { throw 'Could not start the isolated LiteLLM probe' }

    & docker @probeCompose exec -T gateway python /probe.py $StartupTimeoutSeconds
    if ($LASTEXITCODE -ne 0) {
        & docker @probeCompose logs --no-color --tail 20 gateway
        throw 'The gateway response probe failed'
    }

    $probeDeadline = [DateTime]::UtcNow.AddSeconds(30)
    do {
        $probeMatches = $probeCount | & docker @probeCompose exec -T database psql -U fixture -d fixture -v ON_ERROR_STOP=1 -At
        if ($LASTEXITCODE -ne 0) { throw 'Could not query the synthetic spend log' }
        if ($probeMatches -eq '8') { break }
        Start-Sleep -Seconds 1
    } while ([DateTime]::UtcNow -lt $probeDeadline)
    if ($probeMatches -ne '8') { throw 'Expected eight correlated rows in the synthetic spend log' }

    $probeSelect | & docker @probeCompose exec -T database psql -U fixture -d fixture -v ON_ERROR_STOP=1 -P pager=off
    if ($LASTEXITCODE -ne 0) { throw 'Could not read the synthetic spend log' }
} finally {
    try {
        & docker @probeCompose down
        if ($LASTEXITCODE -ne 0) { throw "Could not clean up the test project $probeProject" }
    } finally {
        Pop-Location
    }
}
