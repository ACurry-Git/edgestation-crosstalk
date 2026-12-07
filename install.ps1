# Installs or updates Crosstalk: the EdgeStation widget and its helper app.
# Run in PowerShell:  irm https://github.com/ACurry-Git/edgestation-crosstalk/releases/latest/download/install.ps1 | iex
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$release = 'https://github.com/ACurry-Git/edgestation-crosstalk/releases/latest/download'
$widget = Join-Path $env:APPDATA 'com.edgestation.dashboard\widgets\crosstalk'
$helperDir = Join-Path $env:LOCALAPPDATA 'Crosstalk'
$helper = Join-Path $helperDir 'crosstalk-helper.exe'

Write-Host 'Downloading the widget...'
$zip = Join-Path $env:TEMP 'crosstalk-widget.zip'
Invoke-WebRequest "$release/widget.zip" -OutFile $zip
if (Test-Path $widget) { Remove-Item $widget -Recurse -Force }
Expand-Archive $zip -DestinationPath $widget -Force
Remove-Item $zip

Write-Host 'Downloading the helper...'
Get-Process crosstalk-helper -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Milliseconds 500
New-Item -ItemType Directory -Force $helperDir | Out-Null
Invoke-WebRequest "$release/crosstalk-helper.exe" -OutFile $helper
Unblock-File $helper

# Start the helper with Windows, and now.
$shell = New-Object -ComObject WScript.Shell
$link = $shell.CreateShortcut((Join-Path ([Environment]::GetFolderPath('Startup')) 'Crosstalk helper.lnk'))
$link.TargetPath = $helper
$link.WorkingDirectory = $helperDir
$link.Save()
Start-Process $helper

Write-Host ''
Write-Host "Installed the widget in $widget and the helper in $helperDir."
Write-Host 'In EdgeStation: Settings > Widgets > Installed > Rescan, then add Crosstalk to a page.'
