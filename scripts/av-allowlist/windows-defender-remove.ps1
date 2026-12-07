#requires -RunAsAdministrator
<#
.SYNOPSIS
  撤销 windows-defender-allow.ps1 添加的 cs2k-runner 排除项。
.PARAMETER RunnerPath
  与 allow 时相同的 cs2k-runner.exe 路径。
.PARAMETER ToolDir
  与 allow 时相同的工具目录(可多次给)。
#>
param(
  [string]$RunnerPath = (Join-Path (Get-Location) 'cs2k-runner.exe'),
  [string[]]$ToolDir = @()
)
$ErrorActionPreference = 'Stop'
if (-not (Get-Command Remove-MpPreference -ErrorAction SilentlyContinue)) {
  Write-Error '未找到 Defender 的 Remove-MpPreference。请在你所用 AV 的界面手动移除排除。'
  exit 1
}
$runnerName = Split-Path -Leaf $RunnerPath
$runnerDir  = Split-Path -Parent $RunnerPath
Remove-MpPreference -ExclusionProcess $runnerName -ErrorAction SilentlyContinue
if ($runnerDir) { Remove-MpPreference -ExclusionPath $runnerDir -ErrorAction SilentlyContinue }
foreach ($d in $ToolDir) { Remove-MpPreference -ExclusionPath $d -ErrorAction SilentlyContinue }
Write-Host "已尝试移除 $runnerName / $runnerDir 及指定工具目录的排除。" -ForegroundColor Green
Write-Host "当前剩余 ExclusionPath:" ((Get-MpPreference).ExclusionPath -join ', ')
