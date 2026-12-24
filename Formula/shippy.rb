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
      url "https://github.com/ochorocho/shippy/releases/download/v0.2.10/shippy-darwin-arm64"
      sha256 "6647cd8aea6535c846f9e1173bd0f5c971fb257c649d4524abac290e2443b31e"
    end
    on_intel do
      url "https://github.com/ochorocho/shippy/releases/download/v0.2.10/shippy-darwin-amd64"
      sha256 "9a2211f545524d72a0b239c35a50ec776ae0ba4174b1dffcee9d359cbc1bc9b3"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/ochorocho/shippy/releases/download/v0.2.10/shippy-linux-arm64"
      sha256 "f70286c3472e2dd1e5e116de060093b01e98f6600ea73cb688386e33981cd2cd"
    end
    on_intel do
      url "https://github.com/ochorocho/shippy/releases/download/v0.2.10/shippy-linux-amd64"
      sha256 "37c46715d19d048bbee71233268e43a2c7c16f6062c1012201b07680ad298bd1"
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
