<#
.SYNOPSIS
    Install dtctl (Dynatrace CLI) on Windows.
.DESCRIPTION
    Downloads the latest dtctl release from GitHub and installs it to
    %LOCALAPPDATA%\dtctl. Adds the directory to the user PATH if needed.

    The archive is always checked against the release's checksums.txt, and
    checksums.txt is verified against its Sigstore bundle with cosign, which
    ties it to dtctl's release workflow. cosign is required unless
    DTCTL_REQUIRE_SIGNATURE is set to 0, which checks only the checksum and
    does not detect a tampered release.
.EXAMPLE
    irm https://raw.githubusercontent.com/Dynatrace/dtctl/main/install.ps1 | iex
.EXAMPLE
    $env:DTCTL_REQUIRE_SIGNATURE='0'; irm https://raw.githubusercontent.com/Dynatrace/dtctl/main/install.ps1 | iex
#>

$ErrorActionPreference = 'Stop'

# Determine architecture
$arch = 'amd64'
try {
    if ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture -eq 'Arm64') {
        $arch = 'arm64'
    }
} catch {
    # Fallback for older .NET frameworks where RuntimeInformation is unavailable
}

$repoOwner = 'dynatrace-oss'
$repoName = 'dtctl'

$cosignDocs = 'https://docs.sigstore.dev/cosign/system_config/installation/'
$requireSignature = $env:DTCTL_REQUIRE_SIGNATURE
if ($null -eq $requireSignature) { $requireSignature = '1' }
if ($requireSignature -ne '1' -and $requireSignature -ne '0') {
    Write-Error "DTCTL_REQUIRE_SIGNATURE must be 1 (require a verified signature) or 0 (checksum only), got '$requireSignature'."
    exit 1
}
if ($requireSignature -eq '1' -and -not (Get-Command cosign -ErrorAction SilentlyContinue)) {
    Write-Error ("cosign is required to verify the dtctl release signature, but it is not installed.`n" +
        "  Install cosign: $cosignDocs`n" +
        "  Or skip the signature check (checksum only, does not detect a tampered release):`n" +
        "    `$env:DTCTL_REQUIRE_SIGNATURE='0'; irm https://raw.githubusercontent.com/Dynatrace/dtctl/main/install.ps1 | iex")
    exit 1
}

# Get latest release
Write-Host "Fetching latest release..." -ForegroundColor Cyan
$release = Invoke-RestMethod "https://api.github.com/repos/$repoOwner/$repoName/releases/latest"
$tag = $release.tag_name
Write-Host "Latest release: $tag" -ForegroundColor Green

# Find download URL
$assetName = "dtctl_$($tag.TrimStart('v'))_windows_$arch.zip"
$asset = $release.assets | Where-Object { $_.name -eq $assetName }
if (-not $asset) {
    # Fallback: match by pattern
    $asset = $release.assets | Where-Object { $_.name -match "windows_$arch\.zip$" }
}
if (-not $asset) {
    Write-Error "Could not find Windows $arch asset in release $tag. Available assets: $($release.assets.name -join ', ')"
    exit 1
}

$downloadUrl = $asset.browser_download_url

# Resolve an existing path to its canonical long form to avoid 8.3 short-name issues
# (e.g. C:\Users\LONGUS~1\...). Returns the path unchanged if it doesn't exist.
function Resolve-LongPath {
    param([string]$Path)
    try {
        if (Test-Path $Path) {
            return (Get-Item $Path).FullName
        }
        # For paths that don't exist yet, resolve the parent directory
        $parent = Split-Path $Path -Parent
        $leaf = Split-Path $Path -Leaf
        if ($parent -and (Test-Path $parent)) {
            return Join-Path (Get-Item $parent).FullName $leaf
        }
    } catch {
        Write-Debug "Resolve-LongPath: could not resolve '$Path': $_"
    }
    return $Path
}

# Install directory
$installDir = Join-Path $env:LOCALAPPDATA 'dtctl'
if (-not (Test-Path $installDir)) {
    New-Item -ItemType Directory -Path $installDir -Force | Out-Null
}
$installDir = Resolve-LongPath $installDir

# Download and extract
$tempDir = Resolve-LongPath $env:TEMP
$tempZip = Join-Path $tempDir "dtctl-$tag.zip"
Write-Host "Downloading $($asset.name)..." -ForegroundColor Cyan
Invoke-WebRequest -Uri $downloadUrl -OutFile $tempZip -UseBasicParsing

# Verify the download before anything is extracted.
Write-Host "Verifying $($asset.name)..." -ForegroundColor Cyan
$releaseUrl = "https://github.com/$repoOwner/$repoName/releases/download/$tag"
$checksumsFile = Join-Path $tempDir "dtctl-$tag-checksums.txt"
Invoke-WebRequest -Uri "$releaseUrl/checksums.txt" -OutFile $checksumsFile -UseBasicParsing

if ($requireSignature -eq '1') {
    $bundleFile = "$checksumsFile.sigstore.json"
    Invoke-WebRequest -Uri "$releaseUrl/checksums.txt.sigstore.json" -OutFile $bundleFile -UseBasicParsing
    # cosign reports success on stderr, which Windows PowerShell 5.1 turns into a
    # terminating error under ErrorActionPreference 'Stop'.
    $ErrorActionPreference = 'Continue'
    $cosignOut = & cosign verify-blob $checksumsFile `
        --bundle $bundleFile `
        --certificate-identity-regexp '^https://github\.com/(Dynatrace|dynatrace-oss)/dtctl/\.github/workflows/release\.yml@refs/heads/main$' `
        --certificate-oidc-issuer 'https://token.actions.githubusercontent.com' 2>&1 | Out-String
    $cosignExit = $LASTEXITCODE
    $ErrorActionPreference = 'Stop'
    if ($cosignExit -ne 0) {
        Remove-Item $tempZip, $checksumsFile, $bundleFile -Force -ErrorAction SilentlyContinue
        Write-Error "The signature of checksums.txt for $tag did not verify; not installing.`n$cosignOut"
        exit 1
    }
    Remove-Item $bundleFile -Force -ErrorAction SilentlyContinue
    Write-Host "Signature of checksums.txt verified." -ForegroundColor Green
} else {
    Write-Warning "DTCTL_REQUIRE_SIGNATURE=0, so only the checksum is verified, not the release signature. A checksum does not detect a tampered release. Install cosign ($cosignDocs) to verify it."
}

$expected = $null
foreach ($line in Get-Content $checksumsFile) {
    $parts = $line -split '\s+', 2
    if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $asset.name) {
        $expected = $parts[0].ToLowerInvariant()
    }
}
Remove-Item $checksumsFile -Force -ErrorAction SilentlyContinue
if (-not $expected) {
    Remove-Item $tempZip -Force -ErrorAction SilentlyContinue
    Write-Error "$($asset.name) is not listed in checksums.txt; not installing."
    exit 1
}
$actual = (Get-FileHash -Path $tempZip -Algorithm SHA256).Hash.ToLowerInvariant()
if ($actual -ne $expected) {
    Remove-Item $tempZip -Force -ErrorAction SilentlyContinue
    Write-Error "Checksum mismatch for $($asset.name); not installing. Expected $expected, got $actual."
    exit 1
}
Write-Host "Checksum verified." -ForegroundColor Green

Write-Host "Extracting to $installDir..." -ForegroundColor Cyan
Expand-Archive -Path $tempZip -DestinationPath $installDir -Force

# Clean up temp file (non-fatal — don't fail the install over temp cleanup)
try { Remove-Item $tempZip -Force -ErrorAction SilentlyContinue } catch {}

# Verify the binary exists (check for nested directory from zip structure)
$exePath = Join-Path $installDir 'dtctl.exe'
if (-not (Test-Path $exePath)) {
    # Some zip tools create a nested folder — look one level deeper
    $nested = Get-ChildItem -Path $installDir -Filter 'dtctl.exe' -Recurse -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($nested) {
        # Move all files from nested directory to install root
        $nestedDir = $nested.DirectoryName
        Get-ChildItem -Path $nestedDir | Move-Item -Destination $installDir -Force -ErrorAction SilentlyContinue
        Remove-Item $nestedDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
if (-not (Test-Path $exePath)) {
    Write-Error "dtctl.exe not found in $installDir after extraction."
    exit 1
}

# Add to PATH if not already present
# Resolve existing PATH entries to long paths before comparing, so an 8.3 short-path
# entry already in PATH doesn't cause the long-path version to be added as a duplicate.
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
$resolvedEntries = $userPath -split ';' | ForEach-Object { Resolve-LongPath $_ }
if ($installDir -notin $resolvedEntries) {
    [Environment]::SetEnvironmentVariable('Path', "$userPath;$installDir", 'User')
    $env:Path = "$env:Path;$installDir"
    Write-Host "Added $installDir to user PATH." -ForegroundColor Green
} else {
    Write-Host "$installDir is already in PATH." -ForegroundColor Green
}

# Verify
Write-Host ""
$version = & $exePath version 2>&1
Write-Host "Installed: $version" -ForegroundColor Green
Write-Host ""
Write-Host "Installation complete! Run 'dtctl --help' to get started." -ForegroundColor Green
Write-Host ""
Write-Host "Quick setup:" -ForegroundColor Cyan
Write-Host '  dtctl auth login --context my-env --environment "https://YOUR_ENV.apps.dynatrace.com"' -ForegroundColor White
