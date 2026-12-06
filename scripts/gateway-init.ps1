$ErrorActionPreference = 'Stop'
$envPath = Join-Path $PSScriptRoot '../.env'
if (Test-Path $envPath) {
    throw '.env already exists. Keep the existing secrets.'
}
$lines = foreach ($name in @('POSTGRES_PASSWORD', 'LITELLM_MASTER_KEY', 'LITELLM_SALT_KEY')) {
    $value = [Convert]::ToHexString([System.Security.Cryptography.RandomNumberGenerator]::GetBytes(24))
    if ($name -ne 'POSTGRES_PASSWORD') {
        $value = 'sk-' + $value
    }
    "$name=$value"
}
[System.IO.File]::WriteAllLines($envPath, $lines)
Write-Output 'Created .env'
