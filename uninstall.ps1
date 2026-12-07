# Removes Crosstalk: the widget, the helper, its startup shortcut and its saved Discord sign-in.
Get-Process crosstalk-helper -ErrorAction SilentlyContinue | Stop-Process -Force
Remove-Item (Join-Path $env:APPDATA 'com.edgestation.dashboard\widgets\crosstalk') -Recurse -Force -ErrorAction SilentlyContinue
Remove-Item (Join-Path $env:LOCALAPPDATA 'Crosstalk') -Recurse -Force -ErrorAction SilentlyContinue
Remove-Item (Join-Path $env:APPDATA 'Crosstalk') -Recurse -Force -ErrorAction SilentlyContinue
Remove-Item (Join-Path ([Environment]::GetFolderPath('Startup')) 'Crosstalk helper.lnk') -Force -ErrorAction SilentlyContinue
Write-Host 'Crosstalk removed.'
