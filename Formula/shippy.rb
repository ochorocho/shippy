# Homebrew formula for shippy (prebuilt-binary install).
#
# Install via tap:
#   brew tap ochorocho/shippy https://github.com/ochorocho/shippy
#   brew trust ochorocho/shippy
#   brew install shippy
#
# Do NOT hand-edit the url/sha256 values below — run `make brew-formula`
# (or scripts/update-formula.sh) to bump them for a release; the Release
# workflow does this automatically on tagged builds.
class Shippy < Formula
  desc "Zero-downtime deployment tool for Composer based PHP projects"
  homepage "https://github.com/ochorocho/shippy"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/ochorocho/shippy/releases/download/v0.2.9/shippy-darwin-arm64"
      sha256 "74b86c7a639cde6634c0d0b747915a8bf6a6aa58fa8f773f748d73a501ac7db5"
    end
    on_intel do
      url "https://github.com/ochorocho/shippy/releases/download/v0.2.9/shippy-darwin-amd64"
      sha256 "ad3812f06eeca7dbd51d5422fc28eb297127d4bec86dea077b812e4483563d5e"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/ochorocho/shippy/releases/download/v0.2.9/shippy-linux-arm64"
      sha256 "63f13281121491488e40ed4609b9e50e537e715953db1bf58544943c6beb46fd"
    end
    on_intel do
      url "https://github.com/ochorocho/shippy/releases/download/v0.2.9/shippy-linux-amd64"
      sha256 "8908bf6e0d763af92bb8c3235f436b3321d7c4f6607a352ecc1a7ad3d26ce905"
    end
  end

  def install
    # Exactly one prebuilt binary is staged for the host platform; rename to `shippy`.
    binary = Dir["*"].find { |f| File.file?(f) }
    bin.install binary => "shippy"
  end

  test do
    assert_match "shippy version #{version}", shell_output("#{bin}/shippy version")
    assert_match "Usage:", shell_output("#{bin}/shippy --help")

    # Offline workflow: scaffold a config, validate it, preview a deploy.
    (testpath/"composer.json").write '{"name":"acme/site"}'
    system bin/"shippy", "init"
    assert_path_exists testpath/".shippy.yaml"
    system bin/"shippy", "config", "validate"
    assert_match "composer.json", shell_output("#{bin}/shippy deploy production --dry-run --verbose")
  end
end
