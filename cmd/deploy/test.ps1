# 从任意目录运行。默认仅执行单元测试；-Integration 会创建独立的本地 Docker 测试环境。
[CmdletBinding()]
param(
    [switch]$Integration,
    [ValidateRange(1, 128)][int]$Clients = 24,
    [ValidateRange(1, 100)][int]$Repeat = 1
)

$ErrorActionPreference = 'Stop'
$previousClients = $env:HC_DEPLOY_TEST_CLIENTS
Push-Location -LiteralPath (Join-Path $PSScriptRoot '../..')
try {
    go test "-count=$Repeat" '-shuffle=on' ./cmd/deploy ./middleware ./handler
    if ($LASTEXITCODE -ne 0) { throw '单元测试失败' }
    if ($Integration) {
        $env:HC_DEPLOY_TEST_CLIENTS = "$Clients"
        go test '-tags=integration' '-run=^(TestLocalBuildRecord|TestLiveDeployment)$' '-count=1' '-timeout=8m' -v ./cmd/deploy
        if ($LASTEXITCODE -ne 0) { throw '并发集成测试失败' }
    }
}
finally {
    $env:HC_DEPLOY_TEST_CLIENTS = $previousClients
    Pop-Location
}
