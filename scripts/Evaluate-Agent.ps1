param(
    [ValidateSet('offline','live','report')][string]$Mode = 'offline',
    [ValidateSet('dev','holdout','all')][string]$Split = 'dev',
    [string]$Kind,
    [string]$Case,
    [int]$Repeats = 1,
    [int]$MaxRequests = 100,
    [string]$Output,
    [string]$Baseline,
    [string]$Reviews,
    [string]$Online,
    [string]$Prices
)
$ErrorActionPreference = 'Stop'
$evalArgs = @((Join-Path $PSScriptRoot 'evaluate_agent.py'), '--mode', $Mode, '--split', $Split, '--repeats', "$Repeats", '--max-requests', "$MaxRequests")
foreach ($pair in @(@('--kind',$Kind),@('--case',$Case),@('--output',$Output),@('--baseline',$Baseline),@('--reviews',$Reviews),@('--online',$Online),@('--prices',$Prices))) {
    if ($pair[1]) { $evalArgs += $pair }
}
& python @evalArgs
exit $LASTEXITCODE
