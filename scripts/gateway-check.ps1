$ErrorActionPreference = 'Stop'
Push-Location (Join-Path $PSScriptRoot '..')
try {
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
    Pop-Location
}
