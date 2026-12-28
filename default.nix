{ pkgs ? import <nixpkgs> { } }:

pkgs.buildGoModule {
  pname = "nyanex";
  version = "0.1.0";
  src = pkgs.lib.fileset.toSource {
    root = ./.;
    fileset = pkgs.lib.fileset.unions [ ./cmd ./internal ./go.mod ./go.sum ];
  };
  vendorHash = "sha256-YheOyCmGPm9wI5y0osDBy6Q5BOjLCSbBv+jmx0LaPWc=";
  subPackages = [ "cmd/nyanex" ];
  env.CGO_ENABLED = "0";
  ldflags = [ "-s" "-w" ];
  meta = {
    mainProgram = "nyanex";
    description = "Nyanex receiver and terminal client (Go only)";
    license = pkgs.lib.licenses.mit;
    platforms = pkgs.lib.platforms.linux;
  };
}
