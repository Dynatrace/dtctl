#!/bin/sh
# Install dtctl (Dynatrace CLI) on Linux and macOS.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/Dynatrace/dtctl/main/install.sh | sh
#
# Environment variables:
#   DTCTL_INSTALL_DIR  Override install directory (default: ~/.local/bin on Linux, /usr/local/bin on macOS)
#   GITHUB_TOKEN       GitHub personal access token to avoid API rate-limiting (optional)
#   DTCTL_REQUIRE_SIGNATURE=1
#                      Abort unless cosign is installed and verifies the release
#                      signature (default: verify it when cosign is on PATH)
#
# The archive is always checked against the release's checksums.txt. When cosign
# is installed, checksums.txt itself is verified against its Sigstore bundle,
# which ties it to dtctl's release workflow; without cosign, only the checksum
# is checked, which detects a corrupted download but not a tampered release.

set -e

REPO_OWNER="dynatrace-oss"
REPO_NAME="dtctl"

# Detect OS
OS="$(uname -s)"
case "$OS" in
    Linux)  os="linux" ;;
    Darwin) os="darwin" ;;
    *)      echo "Error: unsupported OS: $OS"; exit 1 ;;
esac

# Detect architecture
ARCH="$(uname -m)"
case "$ARCH" in
    x86_64|amd64)   arch="amd64" ;;
    aarch64|arm64)   arch="arm64" ;;
    *)               echo "Error: unsupported architecture: $ARCH"; exit 1 ;;
esac

# Default install directory
if [ -n "$DTCTL_INSTALL_DIR" ]; then
    install_dir="$DTCTL_INSTALL_DIR"
elif [ "$os" = "darwin" ]; then
    install_dir="/usr/local/bin"
else
    install_dir="$HOME/.local/bin"
fi

# Fetch latest release tag
echo "Fetching latest release..."
if [ -n "$GITHUB_TOKEN" ]; then
    api_response=$(curl -fsSL -H "Authorization: Bearer ${GITHUB_TOKEN}" "https://api.github.com/repos/${REPO_OWNER}/${REPO_NAME}/releases/latest")
else
    api_response=$(curl -fsSL "https://api.github.com/repos/${REPO_OWNER}/${REPO_NAME}/releases/latest")
fi
tag=$(printf '%s' "$api_response" | grep '"tag_name"' | sed 's/.*"tag_name": *"//;s/".*//')
if [ -z "$tag" ]; then
    echo "Error: could not determine latest release."
    exit 1
fi
version="${tag#v}"
echo "Latest release: $tag"

# Download
asset="dtctl_${version}_${os}_${arch}.tar.gz"
url="https://github.com/${REPO_OWNER}/${REPO_NAME}/releases/download/${tag}/${asset}"
tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT

echo "Downloading ${asset}..."
if [ -n "$GITHUB_TOKEN" ]; then
    curl -fsSL -H "Authorization: Bearer ${GITHUB_TOKEN}" "$url" -o "${tmpdir}/${asset}"
else
    curl -fsSL "$url" -o "${tmpdir}/${asset}"
fi

# fetch URL OUT: download a release file, with the token when one is set.
fetch() {
    if [ -n "$GITHUB_TOKEN" ]; then
        curl -fsSL -H "Authorization: Bearer ${GITHUB_TOKEN}" "$1" -o "$2"
    else
        curl -fsSL "$1" -o "$2"
    fi
}

# Verify
release_url="https://github.com/${REPO_OWNER}/${REPO_NAME}/releases/download/${tag}"
echo "Verifying ${asset}..."
fetch "${release_url}/checksums.txt" "${tmpdir}/checksums.txt"

if command -v cosign >/dev/null 2>&1; then
    fetch "${release_url}/checksums.txt.sigstore.json" "${tmpdir}/checksums.txt.sigstore.json"
    if ! cosign verify-blob "${tmpdir}/checksums.txt" \
        --bundle "${tmpdir}/checksums.txt.sigstore.json" \
        --certificate-identity-regexp '^https://github\.com/(Dynatrace|dynatrace-oss)/dtctl/\.github/workflows/release\.yml@' \
        --certificate-oidc-issuer https://token.actions.githubusercontent.com >/dev/null 2>&1; then
        echo "Error: the signature of checksums.txt for ${tag} did not verify; not installing."
        exit 1
    fi
    echo "Signature of checksums.txt verified."
elif [ "$DTCTL_REQUIRE_SIGNATURE" = "1" ]; then
    echo "Error: DTCTL_REQUIRE_SIGNATURE=1 but cosign is not installed (https://docs.sigstore.dev/cosign/system_config/installation/)."
    exit 1
else
    echo "Warning: cosign is not installed, so only the checksum is verified, not the release signature."
    echo "         Install cosign, or set DTCTL_REQUIRE_SIGNATURE=1 to make this an error."
fi

expected=$(awk -v f="$asset" '$2 == f || $2 == "*"f { print $1 }' "${tmpdir}/checksums.txt")
if [ -z "$expected" ]; then
    echo "Error: ${asset} is not listed in checksums.txt; not installing."
    exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
    actual=$(sha256sum "${tmpdir}/${asset}" | awk '{ print $1 }')
elif command -v shasum >/dev/null 2>&1; then
    actual=$(shasum -a 256 "${tmpdir}/${asset}" | awk '{ print $1 }')
else
    echo "Error: neither sha256sum nor shasum is available to verify the download."
    exit 1
fi
if [ "$actual" != "$expected" ]; then
    echo "Error: checksum mismatch for ${asset}; not installing."
    echo "  expected ${expected}"
    echo "  actual   ${actual}"
    exit 1
fi
echo "Checksum verified."

# Extract
echo "Extracting..."
tar -xzf "${tmpdir}/${asset}" -C "$tmpdir"

# Install
mkdir -p "$install_dir"
if [ -w "$install_dir" ]; then
    mv "${tmpdir}/dtctl" "$install_dir/dtctl"
else
    echo "Installing to ${install_dir} (requires sudo)..."
    sudo mv "${tmpdir}/dtctl" "$install_dir/dtctl"
fi
chmod +x "$install_dir/dtctl"

# macOS: remove quarantine attribute
if [ "$os" = "darwin" ] && command -v xattr >/dev/null 2>&1; then
    xattr -d com.apple.quarantine "$install_dir/dtctl" 2>/dev/null || true
fi

# Verify
echo ""
"$install_dir/dtctl" version
echo ""
echo "Installed to ${install_dir}/dtctl"

# Check PATH
case ":$PATH:" in
    *":${install_dir}:"*) ;;
    *)
        echo ""
        echo "NOTE: ${install_dir} is not in your PATH."
        echo "Add it by running:"
        echo ""
        echo "  export PATH=\"\$PATH:${install_dir}\""
        echo ""
        echo "To make it permanent, add that line to ~/.bashrc, ~/.zshrc, or ~/.profile."
        ;;
esac

echo ""
echo "Quick setup:"
echo "  dtctl auth login --context my-env --environment \"https://YOUR_ENV.apps.dynatrace.com\""
