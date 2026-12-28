# SPDX-License-Identifier: AGPL-3.0-only

{ pkgs, lib, config, inputs, ... }:

let
  isLinux = pkgs.stdenv.hostPlatform.isLinux;
  # Docker Desktop forwards host.docker.internal to the host loopback. A native
  # Linux engine only routes it to the default bridge gateway, so services that
  # containers need must also listen there. Never use 0.0.0.0: that would expose
  # the well-known development password to the local network. Change both values
  # if the Docker daemon uses a custom "bip".
  dockerBridgeGateway = "172.17.0.1";
  dockerBridgeSubnet = "172.17.0.0/16";
  devBrokerToken = ''
    broker_token="$(
      set -eu
      broker_state="$DEVENV_STATE/auth-broker"
      umask 077
      mkdir -p "$broker_state"
      broker_token_file="$broker_state/token"
      if [ ! -s "$broker_token_file" ]; then
        broker_tmp="$(mktemp "$broker_state/token.XXXXXXXX")"
        ${pkgs.openssl}/bin/openssl rand -hex 32 > "$broker_tmp"
        # Both processes can start together. Publish only a complete token.
        if ! ln "$broker_tmp" "$broker_token_file" 2>/dev/null; then
          test -s "$broker_token_file"
        fi
        rm -f "$broker_tmp"
      fi
      cat "$broker_token_file"
    )"
  '';
  gtSpecs = {
    aarch64-darwin = {
      suffix = "darwin-arm64";
      sha256 = "5ab926446c03071bfddcc93b32f9a7a4bb5f7b440eaf9bc1bb03823ee35adc75";
    };
    x86_64-darwin = {
      suffix = "darwin-amd64";
      sha256 = "b693908f1938530f556a854a136804af731929cb34d78fff8867f0ae7534e36c";
    };
    x86_64-linux = {
      suffix = "linux-amd64";
      sha256 = "228cc69be2089a4bba06762b262fd61fdc6ce95d92e01e2bce1c29465bbb498e";
    };
    aarch64-linux = {
      suffix = "linux-arm64";
      sha256 = "40267c0d907501843a9fefc1a79ff589716d3ea65f8e92e1821be1d579808282";
    };
  };
  gtSpec = gtSpecs.${pkgs.stdenv.hostPlatform.system};
  gtCli = pkgs.stdenvNoCC.mkDerivation {
    pname = "gitea-cli";
    version = "2.0.0";
    src = pkgs.fetchurl {
      url = "https://gitea.com/gitea/cli/releases/download/v2.0.0/gitea-cli-2.0.0-${gtSpec.suffix}";
      sha256 = gtSpec.sha256;
    };
    dontUnpack = true;
    installPhase = ''
      install -Dm755 "$src" "$out/bin/gt"
    '';
  };
in
{
  packages = [
    pkgs.git
    pkgs.gh
    pkgs.glab
    gtCli
    pkgs.golangci-lint
    pkgs.sqlc
    pkgs.goose
    pkgs.buf
    pkgs.protobuf
    pkgs.protoc-gen-go
    pkgs.protoc-gen-go-grpc
    pkgs.oapi-codegen
    pkgs.air
    pkgs.docker-client
    pkgs.kubectl
    pkgs.kind
    # nixpkgs names the Kubernetes package manager "kubernetes-helm" ("helm" is a synthesizer).
    pkgs.kubernetes-helm
    pkgs.caddy
    pkgs.jq
    pkgs.playwright-driver
    pkgs.playwright-driver.browsers
  ];

  languages.go.enable = true;
  # Use Go 1.26.11 from nixpkgs-unstable for the GO-2026-6859 (CVE-2026-97054) fix
  # while keeping prebuilt Go tools from devenv-nixpkgs (built with 1.27.3) without
  # rebuilding them from source. Remove once devenv-nixpkgs/rolling ships Go >= 1.27.4.
  languages.go.package = inputs.nixpkgs-go.legacyPackages.${pkgs.stdenv.hostPlatform.system}.go_1_26;

  languages.javascript.enable = true;
  languages.javascript.npm.enable = true;
  languages.javascript.package = pkgs.nodejs_24;

  env = {
    BOTBOX_PLAYWRIGHT_MODULE = "${pkgs.playwright-driver}";
    PLAYWRIGHT_BROWSERS_PATH = "${pkgs.playwright-driver.browsers}";
    BOTBOX_COMPUTE_DRIVER = "docker";
    # Host tools use loopback. Trusted egress workers and the auth broker
    # reach Postgres through the Docker host address.
    BOTBOX_EGRESS_DATABASE_URL = "postgres://botbox:botbox@host.docker.internal:15432/botbox?sslmode=disable";
    DATABASE_URL = "postgres://botbox:botbox@127.0.0.1:15432/botbox?sslmode=disable";
    NATS_URL = "nats://127.0.0.1:4222";
    CLAUDE_CLI_VERSION = "2.1.323";
    API_LISTEN_ADDR = "127.0.0.1:8080";
    FRONTEND_URL = "http://127.0.0.1:3000";
    PUBLIC_BASE_URL = "http://127.0.0.1:8000";
    BOTBOX_AUTH_BROKER_URL = "http://127.0.0.1:8085";
    BOTBOX_AUTH_BROKER_PROXY_URL = "http://host.docker.internal:8085";
  };

  # Screencast pipeline (screencasts/). Remotion renders with the Playwright
  # headless shell from this environment instead of downloading its own Chrome.
  scripts.screencast.exec = ''
    set -eu
    cd "$DEVENV_ROOT/screencasts"
    [ -d node_modules ] || npm ci --no-fund --no-audit
    for shell in "$PLAYWRIGHT_BROWSERS_PATH"/chromium_headless_shell-*/chrome-headless-shell-*/chrome-headless-shell; do
      export REMOTION_BROWSER_EXECUTABLE="$shell"
    done
    exec npm run "$@"
  '';

  services.nats = {
    enable = true;
    jetstream.enable = true;
  };

  services.postgres = {
    enable = true;
    # Postgres only warns when the bridge address is absent, for example with
    # Docker Desktop for Linux, and keeps serving loopback.
    listen_addresses = "127.0.0.1" + lib.optionalString isLinux ",${dockerBridgeGateway}";
    # The first six rules are the initdb defaults. Containers can only use the
    # application role and database, and must send the password.
    hbaConf = lib.mkIf isLinux ''
      local all         all                   trust
      host  all         all    127.0.0.1/32   trust
      host  all         all    ::1/128        trust
      local replication all                   trust
      host  replication all    127.0.0.1/32   trust
      host  replication all    ::1/128        trust
      host  botbox      botbox ${dockerBridgeSubnet}  scram-sha-256
    '';
    # Leave 5432 free. devenv otherwise caches a fallback port and keeps
    # listening there after the default port is free again (cachix/devenv#2684).
    port = 15432;
    initialDatabases = [
      {
        name = "botbox";
        user = "botbox";
        pass = "botbox";
      }
    ];
  };

  processes = {
    api.exec = ''
      set -eu
      ${devBrokerToken}
      export BOTBOX_AUTH_BROKER_TOKEN="$broker_token"
      cd backend
      exec air -c .air.toml
    '';
    # The broker exits when its policy database is not reachable at startup.
    auth-broker.after = [ "devenv:processes:postgres" ];
    auth-broker.exec = ''
      set -eu
      ${devBrokerToken}
      export AUTH_BROKER_TOKEN="$broker_token"
      export DATABASE_URL="$BOTBOX_EGRESS_DATABASE_URL"
      set --
      ${lib.optionalString isLinux ''
        # Egress workers reach the broker through the bridge gateway. Docker
        # refuses to publish on an address that the host does not have.
        if ${pkgs.iproute2}/bin/ip -4 -o addr show | grep -qF " ${dockerBridgeGateway}/"; then
          set -- --publish ${dockerBridgeGateway}:8085:8085
        fi
      ''}
      exec docker run --rm --init --cap-drop ALL --security-opt no-new-privileges \
        --security-opt seccomp=backend/internal/compute/docker/chromium-seccomp.json \
        --add-host host.docker.internal:host-gateway \
        --publish 127.0.0.1:8085:8085 "$@" --env AUTH_BROKER_ADDR=0.0.0.0:8085 --env AUTH_BROKER_TOKEN --env DATABASE_URL botbox/auth-broker:dev
    '';
    # Clear the Turbopack dev cache on startup so transient Tailwind v3 ENOENT
    # errors from git checkouts or atomic saves cannot persist across restarts.
    frontend.exec = ''
      set -eu
      rm -rf frontend/.next-dev
      exec npm --prefix frontend run dev
    '';
    caddy.exec = "exec caddy run --config Caddyfile --adapter caddyfile";
  };

  enterShell = ''
    echo "bot.Box dev environment ready"
    go version
  '';
}
