param(
    [string]$GodotExe = 'D:\GoProjects\Godot_v4.7.2-stable_win64_console.exe',
    [string]$OutputDir = (Join-Path (Split-Path (Split-Path $PSScriptRoot -Parent) -Parent) ('cybertown-builds/web-' + (Get-Date -Format 'yyyyMMdd-HHmmss')))
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
$project = Join-Path $repo 'frontend'
if (Test-Path -LiteralPath $OutputDir) { throw 'OutputDir must be a new directory, to avoid mixing releases.' }
New-Item -ItemType Directory -Path $OutputDir -Force | Out-Null
$OutputDir = (Resolve-Path -LiteralPath $OutputDir).Path

function Invoke-GodotChecked([string[]]$Arguments, [string]$LogPath) {
    $result = & $GodotExe @Arguments 2>&1
    $code = $LASTEXITCODE
    $result | Set-Content -LiteralPath $LogPath
    # Godot may report script parse errors without a failing exit code.
    if ($code -ne 0 -or ($result -match 'SCRIPT ERROR:|ERROR:')) {
        throw "Godot failed. Do not upload this directory. See $LogPath"
    }
}

Invoke-GodotChecked @('--headless','--path',$project,'--editor','--import') "$OutputDir.import.log"
Invoke-GodotChecked @('--headless','--path',$project,'--export-debug','Web',"$OutputDir/town.html") "$OutputDir.export.log"
foreach ($file in @('town.html','town.js','town.wasm','town.pck')) {
    if (-not (Test-Path -LiteralPath "$OutputDir/$file")) { throw "Missing export: $file" }
}
$pack = [Text.Encoding]::UTF8.GetString([IO.File]::ReadAllBytes("$OutputDir/town.pck"))
foreach ($script in @('meeting_presentation','meeting_view','negotiation_invite','repair_proposal_panel','memory_journal')) {
    if (-not $pack.Contains($script)) { throw "Export is missing $script. Do not upload." }
}
$sources = [ordered]@{}
foreach ($file in @('meeting_presentation.gd','meeting_view.gd','negotiation_invite.gd','repair_proposal_panel.gd','memory_journal.gd','dialogue_box.gd','web_dialogue_stream.js')) {
    $sources[$file] = (Get-FileHash -LiteralPath "$project/scripts/$file" -Algorithm SHA256).Hash.ToLowerInvariant()
}
$info = [ordered]@{ build = (Split-Path $OutputDir -Leaf); source = $project; scripts = $sources }
[IO.File]::WriteAllText("$OutputDir/build-info.json", ($info | ConvertTo-Json -Depth 4), [Text.UTF8Encoding]::new($false))
$checksums = @(Get-ChildItem -LiteralPath $OutputDir -File | Sort-Object Name | ForEach-Object {
    '{0}  {1}' -f (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant(), $_.Name
})
# LF and no BOM: Linux read must not include a trailing carriage return in filenames.
[IO.File]::WriteAllText("$OutputDir/SHA256SUMS", (($checksums -join "`n") + "`n"), [Text.Encoding]::ASCII)
Write-Host "Web export complete: $OutputDir"
Write-Host 'Upload all files from this directory together. Build logs are outside it.'
