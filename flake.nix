{
  description = "Nyanex Linux receiver and terminal client";
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.05";
  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" ];
    in {
      packages = nixpkgs.lib.genAttrs systems (system: {
        default = import ./default.nix { pkgs = nixpkgs.legacyPackages.${system}; };
      });
    };
}
