# GenomeHub installer (Windows).
#   irm https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.ps1 | iex
# Downloads the latest release, installs to %USERPROFILE%\genomehub, adds it to PATH.
$ErrorActionPreference = "Stop"

$repo = "luizeduardocarvalho/genomehub"
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }

Write-Host "resolving latest release..."
$rel = Invoke-RestMethod "https://api.github.com/repos/$repo/releases/latest"
$tag = $rel.tag_name
$ver = $tag.TrimStart("v")
$asset = "genomehub_${ver}_windows_$arch.zip"
$baseUrl = "https://github.com/$repo/releases/download/$tag"

$dst = "$env:USERPROFILE\genomehub"
New-Item -ItemType Directory -Force $dst | Out-Null

$tmpDir = Join-Path $env:TEMP ("genomehub-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force $tmpDir | Out-Null
try {
	$zip = Join-Path $tmpDir $asset
	$checksumsFile = Join-Path $tmpDir "checksums.txt"

	Write-Host "downloading genomehub $tag (windows/$arch)..."
	Invoke-WebRequest -Uri "$baseUrl/$asset" -OutFile $zip
	Invoke-WebRequest -Uri "$baseUrl/checksums.txt" -OutFile $checksumsFile

	$want = $null
	foreach ($line in Get-Content $checksumsFile) {
		$parts = $line -split '\s+'
		if ($parts.Length -ge 2 -and $parts[1].TrimStart('*') -eq $asset) {
			$want = $parts[0].ToLowerInvariant()
			break
		}
	}
	if (-not $want) {
		throw "checksum for $asset not found in checksums.txt"
	}
	$got = (Get-FileHash -Algorithm SHA256 -Path $zip).Hash.ToLowerInvariant()
	if ($got -ne $want) {
		throw "checksum mismatch for $asset (got $got, want $want)"
	}

	Expand-Archive -Path $zip -DestinationPath $dst -Force
} finally {
	Remove-Item -Recurse -Force $tmpDir -ErrorAction SilentlyContinue
}

# Add to the user PATH if not already present.
$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
$entries = @()
if (-not [string]::IsNullOrWhiteSpace($userPath)) {
	$entries = $userPath -split ';' | Where-Object { $_ -ne '' }
}
$hasDst = $false
foreach ($entry in $entries) {
	if ($entry.TrimEnd('\') -ieq $dst.TrimEnd('\')) {
		$hasDst = $true
		break
	}
}
if (-not $hasDst) {
	$newPath = ($entries + $dst) -join ';'
	[Environment]::SetEnvironmentVariable("Path", $newPath, "User")
	Write-Host "added $dst to your PATH (restart the terminal to use 'genomehub' anywhere)"
}

& "$dst\genomehub.exe" version
Write-Host "done. try: genomehub --help"
