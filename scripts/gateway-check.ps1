$ErrorActionPreference = 'Stop'
Push-Location (Join-Path $PSScriptRoot '..')
$previousKey = $env:LLM_GATEWAY_KEY
$previousURL = $env:LLM_GATEWAY_URL
try {
    $env:LLM_GATEWAY_URL = 'http://127.0.0.1:4000/v1'
    $env:LLM_GATEWAY_KEY = $null
    foreach ($line in Get-Content .env) {
        if ($line.StartsWith('LITELLM_MASTER_KEY=')) {
            $env:LLM_GATEWAY_KEY = $line.Substring('LITELLM_MASTER_KEY='.Length)
        }
    }
    if (!$env:LLM_GATEWAY_KEY) {
        throw 'Missing LITELLM_MASTER_KEY in .env'
    }
    $ready = $false
    for ($attempt = 0; $attempt -lt 60; $attempt++) {
        try {
            $null = Invoke-RestMethod -Uri 'http://127.0.0.1:4000/health/readiness' -TimeoutSec 2
            $ready = $true
            break
        } catch {
            Start-Sleep -Seconds 2
        }
    }
    if (!$ready) {
        throw 'LiteLLM is not ready. Check docker compose logs gateway.'
    }
    go run ./cmd/gateway-check
    if ($LASTEXITCODE -ne 0) {
        throw 'Gateway check failed'
    }
}
finally {
    $env:LLM_GATEWAY_KEY = $previousKey
    $env:LLM_GATEWAY_URL = $previousURL
    Pop-Location
}
