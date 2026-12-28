# Third-party software

The [MIT license](LICENSE) covers Nyanex code. Each dependency and asset keeps its own license.

- The [launcher cat](cmd/nyanex/rofi-cat.svg) is the [Lucide](https://lucide.dev/license) cat from GPUI Kit 0.12.0, recolored Catppuccin Mocha mauve and rendered to PNG at 128×128. The SVG includes the Lucide and Feather notices. The PNG embeds the same notices.
- The interface uses [Catppuccin Mocha](https://github.com/catppuccin/catppuccin) colors, [GPUI](https://github.com/zed-industries/zed/tree/main/crates/gpui) and [GPUI Kit](https://github.com/longbridge/gpui-kit). The Rust dependency versions are in [Cargo.lock](desktop/Cargo.lock). The Go dependency versions are in [go.mod](go.mod).
- The standalone Linux client includes shared libraries and keyboard data from the packages in [desktop-runtime.lock](scripts/desktop-runtime.lock). The packaging script includes the license files provided by those packages.
- The receiver fetches [GitHub CLI](https://github.com/cli/cli), [Codex](https://github.com/openai/codex) and an Ubuntu cloud image separately during worker setup. No VM image or provider credentials are included in this repository.

Before redistributing a compiled bundle, review the notices and source obligations for the exact versions you ship, including the Linux runtime. Keep the corresponding source and license information available alongside any public binaries.
