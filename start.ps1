param([string]$Chat = 'main')
$ErrorActionPreference = 'Stop'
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
    $binary = Join-Path ([IO.Path]::GetTempPath()) ('otsoos-' + [guid]::NewGuid().ToString('N') + '.exe')
    go build -o $binary ./cmd/agent-shell
    if ($LASTEXITCODE -ne 0) { throw 'Build failed.' }
    Write-Host "Chat: $Chat. Type /exit to leave."
    & $binary --interactive --chat $Chat
    if ($LASTEXITCODE -ne 0) { throw 'Agent exited with an error.' }
} finally {
    if ($binary -and (Test-Path -LiteralPath $binary)) { Remove-Item -LiteralPath $binary }
    Pop-Location
}
