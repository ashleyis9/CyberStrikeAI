#requires -RunAsAdministrator
<#
.SYNOPSIS
  给 cs2k-runner 在本机 Windows Defender 里添加排除项(由机器所有者自愿执行)。

.DESCRIPTION
  红队测试机上, cs2k-runner 及其调用的渗透工具可能被杀软**误报**, 导致"还没开测就被杀掉"。
  本脚本走**唯一正当的路径**: 由本机管理员, 对**自己机器**的 Windows Defender, 把 runner 的
  安装目录与进程名加入排除清单。这是透明、可审计、可一键撤销的自管理配置。

  本脚本**不做**任何杀软对抗/免杀/加壳/混淆/进程隐藏/篡改安全软件的手段——那是恶意免杀,
  越界, 而且隐藏手段会污染你自己的测试数据(分不清是目标行为还是被 runner 干扰)。
  正确做法永远是"机器所有者给自己的 AV 显式放行", 而非"让程序躲过 AV"。

  撤销: 运行同目录的 windows-defender-remove.ps1。

.PARAMETER RunnerPath
  cs2k-runner.exe 的完整路径。默认当前目录下的 cs2k-runner.exe。

.PARAMETER ToolDir
  (可选) 渗透工具所在目录, 一并加入路径排除(如 C:\Tools)。可多次给。

.EXAMPLE
  # 以管理员打开 PowerShell:
  .\windows-defender-allow.ps1 -RunnerPath C:\cs2k\cs2k-runner.exe -ToolDir C:\Tools
#>
param(
  [string]$RunnerPath = (Join-Path (Get-Location) 'cs2k-runner.exe'),
  [string[]]$ToolDir = @()
)

$ErrorActionPreference = 'Stop'

if (-not (Get-Command Add-MpPreference -ErrorAction SilentlyContinue)) {
  Write-Error '未找到 Defender 的 Add-MpPreference(本机可能用第三方 AV)。请改用你所用 AV 的"排除/信任"界面手动添加 runner 路径与进程。'
  exit 1
}

$resolved = (Resolve-Path -LiteralPath $RunnerPath -ErrorAction SilentlyContinue)
if (-not $resolved) {
  Write-Warning "runner 路径不存在: $RunnerPath —— 仍将按该路径添加排除(可先放占位), 请确认拼写。"
  $runnerFull = $RunnerPath
} else {
  $runnerFull = $resolved.Path
}
$runnerDir  = Split-Path -Parent $runnerFull
$runnerName = Split-Path -Leaf   $runnerFull

Write-Host "将为以下项添加 Windows Defender 排除(本机, 需管理员):" -ForegroundColor Cyan
Write-Host "  进程: $runnerName"
Write-Host "  目录: $runnerDir"
foreach ($d in $ToolDir) { Write-Host "  工具目录: $d" }

# 进程名排除: 该进程本身不被实时扫描阻断。
Add-MpPreference -ExclusionProcess $runnerName
# 目录排除: runner 所在目录(工作目录里会落 trust 审计/临时文件)。
Add-MpPreference -ExclusionPath $runnerDir
foreach ($d in $ToolDir) {
  if (Test-Path -LiteralPath $d) { Add-MpPreference -ExclusionPath $d }
  else { Write-Warning "工具目录不存在, 跳过: $d" }
}

Write-Host "`n完成。当前 Defender 排除清单:" -ForegroundColor Green
$p = Get-MpPreference
Write-Host "  ExclusionProcess:" ($p.ExclusionProcess -join ', ')
Write-Host "  ExclusionPath   :" ($p.ExclusionPath -join ', ')
Write-Host "`n提示: 这些排除只对本机生效, 可随时用 windows-defender-remove.ps1 撤销。" -ForegroundColor Yellow
