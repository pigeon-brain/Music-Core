$ErrorActionPreference = 'Stop'
if ([string]::IsNullOrWhiteSpace($env:MUSIC_DATABASE_URL)) { throw 'Set MUSIC_DATABASE_URL to the selected PostgreSQL database' }
if ([string]::IsNullOrWhiteSpace($env:MUSIC_STATE_DIR) -or -not [IO.Path]::IsPathRooted($env:MUSIC_STATE_DIR)) { throw 'Set MUSIC_STATE_DIR to an absolute existing writable state directory' }
if (-not (Test-Path -LiteralPath $env:MUSIC_STATE_DIR -PathType Container)) { throw 'MUSIC_STATE_DIR must already exist' }
if ([string]::IsNullOrWhiteSpace($env:MUSIC_CONTROLLER_DIR)) { $env:MUSIC_CONTROLLER_DIR = Join-Path $PSScriptRoot 'controller' }
if ([string]::IsNullOrWhiteSpace($env:MUSIC_TRANSCODE_CACHE_DIR)) { $env:MUSIC_TRANSCODE_CACHE_DIR = Join-Path $env:MUSIC_STATE_DIR 'transcodes' }
if ([string]::IsNullOrWhiteSpace($env:MUSIC_ARTWORK_CACHE_DIR)) { $env:MUSIC_ARTWORK_CACHE_DIR = Join-Path $env:MUSIC_STATE_DIR 'artwork' }
Push-Location -LiteralPath $env:MUSIC_STATE_DIR
try {
    & (Join-Path $PSScriptRoot 'bin/music-core-go.exe') -standalone @args
    $result = $LASTEXITCODE
} finally {
    Pop-Location
}
exit $result
