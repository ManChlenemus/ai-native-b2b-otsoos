param(
    [string]$Chat = 'main',
    [ValidateRange(2049, 131072)][int]$ContextWindow = 65536,
    [ValidateRange(1, 32768)][int]$ResponseTokens = 2048
)
$ErrorActionPreference = 'Stop'
if ($ResponseTokens -ge $ContextWindow) { throw 'ResponseTokens must be smaller than ContextWindow.' }
Push-Location $PSScriptRoot
try {
    docker compose up -d
    if ($LASTEXITCODE -ne 0) { throw 'Docker Compose failed. Start Docker Desktop.' }
    Write-Host 'Waiting for LiteLLM...'
    $ready = $false
    for ($attempt = 0; $attempt -lt 120; $attempt++) {
        try {
            $null = Invoke-RestMethod 'http://127.0.0.1:4000/health/readiness' -TimeoutSec 2
            $ready = $true
            break
        } catch { Start-Sleep -Seconds 2 }
    }
    if (!$ready) { throw 'LiteLLM readiness timeout. Check docker compose logs gateway.' }
    Write-Host 'Waiting for SearXNG...'
    $searchReady = $false
    for ($attempt = 0; $attempt -lt 60; $attempt++) {
        try {
            $null = Invoke-WebRequest -UseBasicParsing 'http://127.0.0.1:8888/healthz' -TimeoutSec 2
            $searchReady = $true
            break
        } catch { Start-Sleep -Seconds 2 }
    }
    if (!$searchReady) { throw 'SearXNG readiness timeout. Check docker compose logs search.' }
    $binary = Join-Path ([IO.Path]::GetTempPath()) ('otsoos-' + [guid]::NewGuid().ToString('N') + '.exe')
    go build -o $binary ./cmd/agent-shell
    if ($LASTEXITCODE -ne 0) { throw 'Build failed.' }
    Write-Host "Chat: $Chat. Type /exit to leave."
    & $binary --interactive --chat $Chat --context-window $ContextWindow --response-tokens $ResponseTokens
    if ($LASTEXITCODE -ne 0) { throw 'Agent exited with an error.' }
} finally {
    if ($binary -and (Test-Path -LiteralPath $binary)) { Remove-Item -LiteralPath $binary }
    Pop-Location
}
