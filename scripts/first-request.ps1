# Run on the Windows preview host. Neither password nor key is printed.
$ErrorActionPreference = 'Stop'
$admin = 'http://127.0.0.1:18081/api/v1'
$headers = @{ 'X-Nexusflow' = '1' }
$session = New-Object Microsoft.PowerShell.Commands.WebRequestSession
$login = @{name='admin';password=(Get-Content -LiteralPath "$env:LOCALAPPDATA\NexusFlow-preview\admin.pass" -Raw)} | ConvertTo-Json
Invoke-RestMethod "$admin/auth/login" -WebSession $session -Headers $headers -ContentType 'application/json' -Method Post -Body $login | Out-Null
try {
    $keyRequest = @{name='first-request';scopes=@('read')} | ConvertTo-Json
    $issued = Invoke-RestMethod "$admin/keys" -WebSession $session -Headers $headers -ContentType 'application/json' -Method Post -Body $keyRequest
    try {
        foreach ($attempt in 1,2) {
            Invoke-RestMethod 'http://127.0.0.1:18080/hello' -Headers @{'X-Api-Key'=$issued.secret} | Select-Object id,counter,path
        }
    } finally {
        Invoke-RestMethod "$admin/keys/$($issued.id)" -WebSession $session -Headers $headers -Method Delete | Out-Null
    }
} finally {
    Invoke-RestMethod "$admin/auth/logout" -WebSession $session -Headers $headers -Method Post | Out-Null
    Remove-Variable login,issued,session -ErrorAction SilentlyContinue
}
