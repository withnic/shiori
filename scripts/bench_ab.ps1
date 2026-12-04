<#
.SYNOPSIS
    A/B benchmark harness comparing Claude Code exploration with and without shiori.

.DESCRIPTION
    Runs identical read-only exploration tasks against a target repository under
    fresh Claude Code sessions (`claude -p --output-format json --no-session-persistence`)
    and aggregates token usage, cache tokens, turns, duration, and cost into a
    Markdown comparison report.

.EXAMPLE
    pwsh -File scripts/bench_ab.ps1 -DryRun
    pwsh -File scripts/bench_ab.ps1
    pwsh -File scripts/bench_ab.ps1 -Variants baseline,shiori_strict -Model sonnet
    pwsh -File scripts/bench_ab.ps1 -RepoPath C:\path\to\big-repo -TasksFile my_tasks.json
#>
[CmdletBinding()]
param(
    [string]$RepoPath = ".",
    [string]$TasksFile = "",
    [string[]]$Variants = @("baseline", "shiori_soft", "shiori_strict"),
    [string]$Model = "",
    [string]$OutputRoot = "bench_results",
    [switch]$DryRun
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$resolvedRepo = (Resolve-Path -Path $RepoPath).Path
$timestamp = Get-Date -Format "yyyyMMdd_HHmmss"
$outDir = Join-Path (Join-Path $resolvedRepo $OutputRoot) $timestamp

# Default tasks tailored to the shiori repository itself.
# For other repositories, pass -TasksFile <path.json> with [{"id":"...","prompt":"..."}].
$defaultTasks = @(
    [ordered]@{
        id     = "T1_pinpoint"
        prompt = "E_SLICE_TOO_LARGE エラーが発生する全条件（行数の閾値・--context・all・--force の扱い）と、該当する本番コードのファイルパス・行番号を簡潔に答えてください。ファイルの編集は不要です。"
    },
    [ordered]@{
        id     = "T2_callsites"
        prompt = "pathutil.ResolveSafePath を呼び出している本番コード（*_test.go を除く）をすべて列挙し、ファイルパス・関数名・行番号を簡潔に答えてください。ファイルの編集は不要です。"
    },
    [ordered]@{
        id     = "T3_parser_edge"
        prompt = "TypeScript のジェネリックアロー関数で、戻り値型のインラインオブジェクト型 `{ ... }` を関数本体と誤認しないための実装箇所（ファイルパス・関数名・行番号）と仕組みを簡潔に説明してください。ファイルの編集は不要です。"
    },
    [ordered]@{
        id     = "T4_hook_nonblock"
        prompt = "pre-commit フック登録の実装箇所（ファイルパス・関数名・行番号）と、shiori 未導入環境でも git commit をブロックしないためのコマンド文字列を簡潔に答えてください。ファイルの編集は不要です。"
    }
)

if ($TasksFile -ne "") {
    $tasks = Get-Content -Path $TasksFile -Raw -Encoding UTF8 | ConvertFrom-Json
} else {
    $tasks = $defaultTasks
}

function Get-VariantConfig {
    param([string]$Name)
    switch ($Name) {
        "baseline" {
            return @{
                Name            = "baseline"
                AllowedTools    = @("Read", "Grep", "Glob", "Bash(git *)", "Bash(rg *)", "Bash(grep *)", "Bash(ls *)")
                DisallowedTools = @("Bash(shiori*)", "Edit", "Write")
                AppendPrompt    = "BENCHMARK MODE (BASELINE): Do NOT use the shiori CLI command or read .shiori/index.tsv. Use standard tools (Grep, Glob, Read) to investigate the repository and answer concisely. Do not modify any files."
            }
        }
        "shiori_soft" {
            return @{
                Name            = "shiori_soft"
                AllowedTools    = @("Read", "Grep", "Glob", "Bash(shiori *)", "Bash(git *)")
                DisallowedTools = @("Edit", "Write")
                AppendPrompt    = "BENCHMARK MODE (SHIORI SOFT): Prefer shiori find <query> --read 3 to get coordinates AND inline code of top matches in a single turn (tests are excluded by default; add --include-tests if needed). When reading multiple ranges, use batch shiori slice file1:10-40 file2:50-90 in one command instead of separate calls. Use shiori grep <pattern> for non-symbol text search. Never read .shiori/index.tsv directly. Do not modify any files."
            }
        }
        "shiori_strict" {
            return @{
                Name            = "shiori_strict"
                AllowedTools    = @("Read", "Bash(shiori *)")
                DisallowedTools = @("Grep", "Glob", "Bash(rg*)", "Edit", "Write")
                AppendPrompt    = "BENCHMARK MODE (SHIORI STRICT): Built-in Grep/Glob and rg are disabled. Always start with shiori find <query> --read 3 to locate symbols AND read top matches in 1 turn (tests are excluded by default; add --include-tests if needed). To read additional ranges, batch them in ONE command: shiori slice file1:10-40 file2:50-90 (<=80L allows :all). Use shiori grep <pattern> for non-symbol text search. Never read .shiori/index.tsv directly. Do not modify any files."
            }
        }
        default {
            throw "Unknown variant: $Name (expected baseline, shiori_soft, or shiori_strict)"
        }
    }
}

function Format-PctDelta {
    param([double]$Base, [double]$Current)
    if ($Base -le 0) { return "-" }
    $pct = (($Current - $Base) / $Base) * 100.0
    $sign = if ($pct -ge 0) { "+" } else { "" }
    return ("{0}{1:F1}%" -f $sign, $pct)
}

if (-not $DryRun) {
    New-Item -ItemType Directory -Path $outDir -Force | Out-Null
}

$results = New-Object System.Collections.Generic.List[object]

Push-Location $resolvedRepo
try {
    for ($ti = 0; $ti -lt $tasks.Count; $ti++) {
        $task = $tasks[$ti]
        $taskId = $task.id
        $taskPrompt = $task.prompt

        # Rotate variant execution order per task to counterbalance prompt-cache order bias.
        $orderedVariants = New-Object System.Collections.Generic.List[string]
        $vCount = $Variants.Count
        for ($vi = 0; $vi -lt $vCount; $vi++) {
            $orderedVariants.Add($Variants[($vi + $ti) % $vCount])
        }

        foreach ($variantName in $orderedVariants) {
            $cfg = Get-VariantConfig -Name $variantName
            $cliArgs = New-Object System.Collections.Generic.List[string]
            $cliArgs.Add("-p")
            $cliArgs.Add("--safe-mode")
            $cliArgs.Add("--output-format")
            $cliArgs.Add("json")
            $cliArgs.Add("--no-session-persistence")
            $cliArgs.Add("--permission-mode")
            $cliArgs.Add("dontAsk")
            if ($Model -ne "") {
                $cliArgs.Add("--model")
                $cliArgs.Add($Model)
            }
            if ($cfg.AllowedTools.Count -gt 0) {
                $cliArgs.Add("--allowedTools")
                $cliArgs.Add(($cfg.AllowedTools -join ","))
            }
            if ($cfg.DisallowedTools.Count -gt 0) {
                $cliArgs.Add("--disallowedTools")
                $cliArgs.Add(($cfg.DisallowedTools -join ","))
            }
            $cliArgs.Add("--append-system-prompt")
            $cliArgs.Add($cfg.AppendPrompt)

            Write-Host ("[{0}] running {1} / {2} ..." -f (Get-Date -Format "HH:mm:ss"), $taskId, $variantName)

            if ($DryRun) {
                Write-Host ("  DRY-RUN: <prompt> | claude {0}" -f (($cliArgs | Select-Object -First 12) -join " "))
                continue
            }

            $sw = [System.Diagnostics.Stopwatch]::StartNew()
            $rawLines = $taskPrompt | & claude @cliArgs 2>&1
            $exitCode = $LASTEXITCODE
            $sw.Stop()

            $rawText = ($rawLines | Out-String).Trim()
            $rawFile = Join-Path $outDir ("{0}_{1}.json" -f $taskId, $variantName)
            Set-Content -Path $rawFile -Value $rawText -Encoding UTF8

            $status = "ok"
            $turns = 0
            $durationMs = [int64]$sw.ElapsedMilliseconds
            $inputTok = [int64]0
            $cacheCreateTok = [int64]0
            $cacheReadTok = [int64]0
            $outputTok = [int64]0
            $costUsd = [double]0.0
            $answerText = ""

            try {
                # Claude may emit leading warning lines before the JSON object; extract from first '{'.
                $jsonStart = $rawText.IndexOf("{")
                if ($jsonStart -lt 0) {
                    throw "No JSON object in output"
                }
                $parsed = ($rawText.Substring($jsonStart)) | ConvertFrom-Json
                if ($parsed.PSObject.Properties["is_error"] -and $parsed.is_error) {
                    $status = "error"
                }
                if ($exitCode -ne 0) {
                    $status = "exit_$exitCode"
                }
                if ($parsed.PSObject.Properties["num_turns"]) { $turns = [int]$parsed.num_turns }
                if ($parsed.PSObject.Properties["duration_ms"]) { $durationMs = [int64]$parsed.duration_ms }
                if ($parsed.PSObject.Properties["total_cost_usd"]) { $costUsd = [double]$parsed.total_cost_usd }
                if ($parsed.PSObject.Properties["result"]) { $answerText = [string]$parsed.result }
                if ($parsed.PSObject.Properties["usage"] -and $null -ne $parsed.usage) {
                    $u = $parsed.usage
                    if ($u.PSObject.Properties["input_tokens"]) { $inputTok = [int64]$u.input_tokens }
                    if ($u.PSObject.Properties["cache_creation_input_tokens"]) { $cacheCreateTok = [int64]$u.cache_creation_input_tokens }
                    if ($u.PSObject.Properties["cache_read_input_tokens"]) { $cacheReadTok = [int64]$u.cache_read_input_tokens }
                    if ($u.PSObject.Properties["output_tokens"]) { $outputTok = [int64]$u.output_tokens }
                }
            } catch {
                $status = "parse_error"
                $answerText = $rawText
            }

            $ansFile = Join-Path $outDir ("{0}_{1}_answer.md" -f $taskId, $variantName)
            Set-Content -Path $ansFile -Value $answerText -Encoding UTF8

            $totalIn = $inputTok + $cacheCreateTok + $cacheReadTok
            $results.Add([pscustomobject]@{
                Task        = $taskId
                Variant     = $variantName
                Status      = $status
                Turns       = $turns
                DurationSec = [math]::Round($durationMs / 1000.0, 2)
                Input       = $inputTok
                CacheCreate = $cacheCreateTok
                CacheRead   = $cacheReadTok
                TotalIn     = $totalIn
                Output      = $outputTok
                CostUSD     = [math]::Round($costUsd, 4)
            })
        }
    }
} finally {
    Pop-Location
}

if ($DryRun) {
    Write-Host "Dry-run complete."
    exit 0
}

# Build Markdown report
$md = New-Object System.Collections.Generic.List[string]
$md.Add("# shiori A/B Benchmark Report ($timestamp)")
$md.Add("")
$md.Add("- Repo: ``$resolvedRepo``")
$md.Add("- Variants: ``$($Variants -join ", ")``")
if ($Model -ne "") { $md.Add("- Model: ``$Model``") }
$md.Add("")
$md.Add("## Per-Task Results")
$md.Add("")
$md.Add("| Task | Variant | Status | Turns | Time(s) | Input | CacheCreate | CacheRead | TotalIn | Output | Cost($) |")
$md.Add("| :--- | :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |")
foreach ($r in $results) {
    $md.Add("| $($r.Task) | $($r.Variant) | $($r.Status) | $($r.Turns) | $($r.DurationSec) | $($r.Input) | $($r.CacheCreate) | $($r.CacheRead) | $($r.TotalIn) | $($r.Output) | $($r.CostUSD) |")
}

$md.Add("")
$md.Add("## Aggregate Summary (vs baseline)")
$md.Add("")
$md.Add("| Variant | OK/Total | Turns | Time(s) | TotalIn | Output | Cost($) | TotalIn Delta | Cost Delta |")
$md.Add("| :--- | :---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |")

$baseRows = @($results | Where-Object { $_.Variant -eq "baseline" })
$baseTotalIn = ($baseRows | Measure-Object -Property TotalIn -Sum).Sum
$baseCost = ($baseRows | Measure-Object -Property CostUSD -Sum).Sum

foreach ($v in $Variants) {
    $rows = @($results | Where-Object { $_.Variant -eq $v })
    $okCount = @($rows | Where-Object { $_.Status -eq "ok" }).Count
    $sumTurns = ($rows | Measure-Object -Property Turns -Sum).Sum
    $sumTime = [math]::Round(($rows | Measure-Object -Property DurationSec -Sum).Sum, 2)
    $sumIn = ($rows | Measure-Object -Property TotalIn -Sum).Sum
    $sumOut = ($rows | Measure-Object -Property Output -Sum).Sum
    $sumCost = [math]::Round(($rows | Measure-Object -Property CostUSD -Sum).Sum, 4)
    $inDelta = if ($v -eq "baseline") { "base" } else { Format-PctDelta -Base $baseTotalIn -Current $sumIn }
    $costDelta = if ($v -eq "baseline") { "base" } else { Format-PctDelta -Base $baseCost -Current $sumCost }
    $md.Add("| $v | $okCount/$($rows.Count) | $sumTurns | $sumTime | $sumIn | $sumOut | $sumCost | $inDelta | $costDelta |")
}

$summaryPath = Join-Path $outDir "summary.md"
$reportText = ($md -join "`n") + "`n"
Set-Content -Path $summaryPath -Value $reportText -Encoding UTF8

Write-Host ""
Write-Host $reportText
Write-Host "Saved full results to: $outDir"
