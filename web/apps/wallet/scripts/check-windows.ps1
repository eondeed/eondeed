# 检查 Windows 安装包：静默安装，后台能用，应用能启动和退出，最后卸载。
# 会真的安装和卸载，只在 GitHub Actions 的机器上运行。
#
#   check-windows.ps1 <setup.exe> <截图保存到>
param([string]$Setup, [string]$Shot)
$ErrorActionPreference = "Stop"

Start-Process $Setup -ArgumentList "/S" -Wait
$dir = "$env:LOCALAPPDATA\EonDeed Wallet"
$main = "$dir\eondeed-wallet.exe"
foreach ($f in $main, "$dir\rwa.exe") { if (-not (Test-Path $f)) { throw "没有装上 $f" } }
# 用到了要另外安装的 VC 运行库的话，干净的电脑上打不开。
if ([Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($main)) -match "VCRUNTIME140") { throw "应用依赖 VC 运行库" }

node "$PSScriptRoot\check-backend.mjs" "$dir\rwa.exe"
if ($LASTEXITCODE -ne 0) { throw "钱包后台不正常" }

$env:RWA_HOME = Join-Path $env:RUNNER_TEMP "wallet-home"
$app = Start-Process $main -PassThru
Start-Sleep 15
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
$area = [Windows.Forms.Screen]::PrimaryScreen.Bounds
$image = New-Object Drawing.Bitmap $area.Width, $area.Height
[Drawing.Graphics]::FromImage($image).CopyFromScreen($area.Location, [Drawing.Point]::Empty, $area.Size)
$image.Save($Shot)

$app.Refresh()
if ($app.HasExited) { throw "应用启动后退出了" }
if ($app.MainWindowTitle -ne "EonDeed") { throw "窗口标题不对：$($app.MainWindowTitle)" }
# 窗口要整个落在任务栏以外的区域里，不然下面的按钮会被挡住。四边的阴影算在窗口里，放宽 12 像素。
Add-Type -Namespace Win -Name Api -MemberDefinition @'
[StructLayout(LayoutKind.Sequential)] public struct Rect { public int Left, Top, Right, Bottom; }
[DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr window, out Rect rect);
'@
$r = New-Object Win.Api+Rect
[void][Win.Api]::GetWindowRect($app.MainWindowHandle, [ref]$r)
$work = [Windows.Forms.Screen]::PrimaryScreen.WorkingArea
Write-Host "窗口 $($r.Left),$($r.Top) 到 $($r.Right),$($r.Bottom)，可用区域 $($work.Width)x$($work.Height)"
if ($r.Left -lt -12 -or $r.Top -lt -12 -or $r.Right -gt $work.Right + 12 -or $r.Bottom -gt $work.Bottom + 12) { throw "窗口超出了屏幕" }
$backend = @(Get-CimInstance Win32_Process -Filter "Name='rwa.exe'")
if ($backend.Count -ne 1 -or $backend[0].ParentProcessId -ne $app.Id) { throw "应用没有启动钱包后台" }
if ((Get-Process -Id $backend[0].ProcessId).MainWindowHandle -ne 0) { throw "钱包后台弹出了命令行窗口" }

[void]$app.CloseMainWindow()
if (-not $app.WaitForExit(10000)) { throw "关掉窗口后应用没有退出" }
Start-Sleep 3
if (Get-Process rwa -ErrorAction SilentlyContinue) { throw "应用退出后，钱包后台还在运行" }

Start-Process "$dir\uninstall.exe" -ArgumentList "/S" -Wait
for ($i = 0; $i -lt 30 -and (Test-Path $main); $i++) { Start-Sleep 1 }
if (Test-Path $main) { throw "卸载后文件还在" }
Write-Host "$(Split-Path $Setup -Leaf) 正常"
