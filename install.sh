#!/bin/sh
# Install dtctl (Dynatrace CLI) on Linux and macOS.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/Dynatrace/dtctl/main/install.sh | sh
#
# Environment variables:
#   DTCTL_INSTALL_DIR  Override install directory (default: ~/.local/bin on Linux, /usr/local/bin on macOS)
#   GITHUB_TOKEN       GitHub personal access token to avoid API rate-limiting (optional)
#   DTCTL_REQUIRE_SIGNATURE
#                      unset (default): verify the release signature if cosign is installed,
#                        otherwise check only the checksum and print a warning
#                      1: require cosign and a verified release signature (strict mode)
#                      0: check only the checksum, even if cosign is installed
#                      Set it on the sh side of the pipe:
#                        curl -fsSL .../install.sh | DTCTL_REQUIRE_SIGNATURE=1 sh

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

cosign_docs="https://docs.sigstore.dev/cosign/system_config/installation/"
have_cosign=0
if command -v cosign >/dev/null 2>&1; then
    have_cosign=1
fi
# verify_signature: 1 = verify with cosign, 0 = checksum only.
case "${DTCTL_REQUIRE_SIGNATURE-}" in
    "")
        verify_signature=$have_cosign
        ;;
    1)
        if [ "$have_cosign" != "1" ]; then
            echo "Error: DTCTL_REQUIRE_SIGNATURE=1 requires cosign to verify the dtctl release signature, but it is not installed."
            echo "  Install cosign: ${cosign_docs}"
            exit 1
        fi
        verify_signature=1
        ;;
    0)
        verify_signature=0
        ;;
    *)
        echo "Error: DTCTL_REQUIRE_SIGNATURE must be 1 (require a verified signature) or 0 (checksum only), got '${DTCTL_REQUIRE_SIGNATURE}'."
        exit 1
        ;;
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

if [ "$verify_signature" = "1" ]; then
    fetch "${release_url}/checksums.txt.sigstore.json" "${tmpdir}/checksums.txt.sigstore.json"
    if ! cosign_out=$(cosign verify-blob "${tmpdir}/checksums.txt" \
        --bundle "${tmpdir}/checksums.txt.sigstore.json" \
        --certificate-identity-regexp '^https://github\.com/(Dynatrace|dynatrace-oss)/dtctl/\.github/workflows/release\.yml@refs/heads/main$' \
        --certificate-oidc-issuer https://token.actions.githubusercontent.com 2>&1); then
        echo "Error: the signature of checksums.txt for ${tag} did not verify; not installing."
        echo "$cosign_out"
        exit 1
    fi
    echo "Signature of checksums.txt verified."
elif [ "$have_cosign" = "1" ]; then
    echo "Warning: DTCTL_REQUIRE_SIGNATURE=0, so only the checksum is verified, not the release signature."
    echo "         A checksum detects a corrupted download, not a tampered release."
else
    echo "Warning: cosign is not installed, so only the checksum is verified, not the release signature."
    echo "         A checksum detects a corrupted download, not a tampered release. To verify the signature:"
    echo "           - install cosign (${cosign_docs}) and rerun this script, or"
    echo "           - install with Homebrew: brew install dynatrace-oss/tap/dtctl"
    echo "         Set DTCTL_REQUIRE_SIGNATURE=1 to refuse installing without a verified signature."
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
