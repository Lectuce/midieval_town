param(
    [string]$GodotExe = 'D:\GoProjects\Godot_v4.7.2-stable_win64_console.exe',
    [string]$OutputDir = (Join-Path $env:TEMP ('cybertown-ui-' + (Get-Date -Format 'yyyyMMdd-HHmmss')))
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
$previousSnapshots = $env:CYBERTOWN_ACCEPTANCE_DIR
Push-Location $repo
try {
    New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null
    $env:CYBERTOWN_ACCEPTANCE_DIR = (Resolve-Path -LiteralPath $OutputDir).Path
    & go test ./internal/game ./internal/game/negotiation -run 'Test(PresentationAcceptanceSnapshots|RepairPresentationSnapshots)$' -count=1
    if ($LASTEXITCODE -ne 0) { throw 'Domain snapshot tests failed.' }
    $result = & $GodotExe --headless --path "$repo/frontend" --editor --import 2>&1
    $exitCode = $LASTEXITCODE
    $result | Set-Content -LiteralPath "$OutputDir/import.log"
    if ($exitCode -ne 0 -or ($result -match 'SCRIPT ERROR:|Compile Error:|Parse Error:')) { throw 'Godot import failed. See import.log.' }
    $result = & $GodotExe --headless --path "$repo/frontend" --script res://verification/meeting_ui_test.gd 2>&1
    $exitCode = $LASTEXITCODE
    $result | Set-Content -LiteralPath "$OutputDir/meeting-ui.log"
    if ($exitCode -ne 0 -or ($result -match 'SCRIPT ERROR:|ERROR:')) { throw 'Meeting UI validation failed. See meeting-ui.log.' }
    Write-Host "Meeting UI validation passed. Evidence: $OutputDir"
} finally {
    $env:CYBERTOWN_ACCEPTANCE_DIR = $previousSnapshots
    Pop-Location
}
