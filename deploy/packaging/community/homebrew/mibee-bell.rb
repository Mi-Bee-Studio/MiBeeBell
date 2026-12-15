# Homebrew formula TEMPLATE — do not publish as-is.
# v0.2.1 predates the darwin release assets; un-template (version + sha256)
# at the first release that ships mibee-bell-darwin-{amd64,arm64}, then copy
# into the org tap repo as Formula/mibee-bell.rb (brew install mibee-bell/tap/mibee-bell).
class MibeeBell < Formula
  desc "Lightweight self-hosted alert hub — single binary, zero cloud dependency"
  homepage "https://github.com/Mi-Bee-Studio/MiBeeBell"
  version "X.Y.Z"
  license "AGPL-3.0-only"

  on_macos do
    if Hardware::CPU.intel?
      url "https://github.com/Mi-Bee-Studio/MiBeeBell/releases/download/v#{version}/mibee-bell-darwin-amd64"
      sha256 "TODO-sha256-from-checksums.txt"
    else
      url "https://github.com/Mi-Bee-Studio/MiBeeBell/releases/download/v#{version}/mibee-bell-darwin-arm64"
      sha256 "TODO-sha256-from-checksums.txt"
    end
  end

  def install
    binary = "mibee-bell-darwin-#{Hardware::CPU.intel? ? "amd64" : "arm64"}"
    bin.install binary => "mibee-bell"
  end

  service do
    run [opt_bin/"mibee-bell", "-listen", "127.0.0.1:9080"]
    keep_alive true
    run_type :immediate
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/mibee-bell -version")
  end
end
