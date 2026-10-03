$ErrorActionPreference = 'Stop'
$taskCompiler = Join-Path $env:WINDIR 'Microsoft.NET\Framework\v4.0.30319\csc.exe'
$taskOutput = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\desktop\native\musicbee'))
New-Item -ItemType Directory -Force -Path $taskOutput | Out-Null
& $taskCompiler /nologo /target:library /platform:x86 /optimize+ /reference:System.dll /reference:System.Core.dll /reference:System.Windows.Forms.dll "/out:$taskOutput\mb_MusicCoreHistory.dll" (Join-Path $PSScriptRoot 'HistoryPlugin.cs')
if ($LASTEXITCODE -ne 0) { throw 'MusicBee history adapter build failed' }
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'LICENSE') -Destination (Join-Path $taskOutput 'LICENSE.txt')
