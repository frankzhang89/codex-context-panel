param([string]$Version,[switch]$SkipBuild)
$ErrorActionPreference="Stop"
Push-Location (Split-Path $PSScriptRoot)
try {
 $dest="dist/market/plugins/codex-context-panel"
 New-Item -Force -ItemType Directory "$dest/bin","dist/market/.agents/plugins" | Out-Null
 if (!$SkipBuild) {
  npm.cmd ci --prefix ui
  if ($LASTEXITCODE) {throw "npm ci failed"}
  npm.cmd --prefix ui run build
  if ($LASTEXITCODE) {throw "UI build failed"}
  $env:CGO_ENABLED="0"
  go build -trimpath -ldflags="-s -w" -o "$dest/bin/codex-context-panel.exe" .
  if ($LASTEXITCODE) {throw "Go build failed"}
 }
 Copy-Item plugin/*.json $dest
 Copy-Item marketplace/.agents/plugins/marketplace.json dist/market/.agents/plugins
 $manifest=Get-Content -Raw "$dest/plugin.json" | ConvertFrom-Json
 if (!$Version) { $Version=$manifest.version }
 if($manifest.version -ne $Version){throw "Manifest version mismatch"}
 $mcp=Get-Content -Raw "$dest/mcp.json" | ConvertFrom-Json
 $command=$mcp.mcpServers.'codex-context-panel'.command
 if ($mcp.'$schema' -ne 'https://agent-plugins.org/schemas/1.0.0/mcp.schema.json' -or $command -ne './bin/codex-context-panel.exe' -or !(Test-Path -LiteralPath (Join-Path $dest $command) -PathType Leaf)) {
  throw "Invalid packaged stdio configuration or missing Windows executable"
 }
 $zip=Join-Path (Resolve-Path dist) "codex-context-panel-$Version-windows-amd64.zip"
 [IO.Compression.ZipFile]::CreateFromDirectory((Resolve-Path dist/market).Path, "$zip.tmp", [IO.Compression.CompressionLevel]::Optimal, $false)
 Move-Item -Force -LiteralPath "$zip.tmp" -Destination $zip
 $hash=(Get-FileHash $zip -Algorithm SHA256).Hash.ToLowerInvariant()
 "$hash  $(Split-Path -Leaf $zip)" | Set-Content -Encoding ascii "$zip.sha256"
} finally {Pop-Location}
