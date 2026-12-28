# Nyanex setup guide

[Back to the project](../README.md)

## Build and run

Build on Linux with Go 1.25 or newer, rustup, a C/C++ toolchain, pkg-config and the development libraries for fontconfig, X11, xkbcommon and Wayland. The desktop pins Rust in `desktop/rust-toolchain`. The GUI needs a graphical session and a Vulkan driver. For a Debian or Ubuntu build machine with Go and rustup already installed, start with these packages.

```sh
sudo apt install build-essential pkg-config libfontconfig1-dev libx11-dev libxcb1-dev libxkbcommon-dev libxkbcommon-x11-dev libwayland-dev libvulkan-dev libssl-dev
```

Run from the repository root.

```sh
scripts/build-desktop
export PATH="$PWD/bin/desktop:$PATH"
nyanex
```

Keep the two executables in `bin/desktop` together on the client. The GUI communicates with the Go transport over private process pipes. The receiver only needs the static Go executable. The Nix package builds the Go component alone. For a single-file desktop installation, use the signed desktop release below.

## Try it on one PC

1. Install Codex CLI on the receiver. The protocol check used 0.180.0. If Codex is already signed in with ChatGPT under your receiver user, keep that session. Otherwise run `codex login` first.
2. Run `nyanex init` and copy the receiver fingerprint. This also writes a private WireGuard profile. Skip the network installation instructions for local use. Start `nyanex host --local`.
3. Open `nyanex` on the same computer. Choose **This computer**, enter a device name and paste the fingerprint. Existing client profiles load automatically. **Change receiver** replaces the saved profile when you pair. Choose **Back** or press Escape to keep the saved profile.
4. Compare the device fingerprint with the receiver using **p**. Press **a** on the receiver to approve. Request a project in the GUI, approve that request on the receiver and open the project.
5. Choose a model and effort in the composer. Press Enter to send or Shift+Enter for a line break. Expand command rows to read the output. The right panel shows available token counts and VM activity. Use **Stop** to interrupt a turn. Switching chats requires the current turn to finish or stop.

### Images in chat

Update both the desktop and receiver and restart the receiver. Copy an image, focus the chat box and press **Ctrl + V**. Add text if you like, then press **Enter**. Click **×** to remove a draft image. Paste up to four images totaling 8 MiB per message. Each can be up to 8192 pixels per side and 16 megapixels. PNG and JPEG are sent directly. The client converts WebP, GIF and BMP clipboard images to a still PNG.

Codex can use `vm_view_image` to inspect and show PNG or JPEG files, including screenshots, from `/work` or `/tmp` inside the project VM. It follows the same approval settings as commands. Merely writing a file in a shell does not transfer it. Click a thumbnail for a larger view, press **Esc** to return or choose **Attach to message** to send it again. Old images stay visible when you reopen a chat. A fresh Codex thread receives only the text replay until you attach images again.

### Desktop controls

- Hover the composer ring to see the latest context percentage and token count (for example, **62% used · 160k/258.4k tokens**). The percentage reflects the latest model request. The ring stays empty until the receiver reports usage.
- Codex decides when to compact long conversations. Click the ring or send `/compact` to compact a live, idle chat manually. Watch the activity line for progress. A completion marker stays in the transcript. Compacting uses Codex and can consume usage. Opening an old chat creates a live context on the next message.
- Use **…** beside a project or chat to rename or delete it. Close a project before editing it. Deleting a chat removes its transcript, recap and stored images. **Deleting a project also removes its VM disk and files.** Both require confirmation.
- Press **Ctrl + +** (or **Ctrl + =**) and **Ctrl + −** to scale the interface from 70% to 160%. **Ctrl + 0** resets it. Zoom applies to the current app session.

Chat works before VM setup. For commands, prepare the VM below. The first approved command boots it. Each command runs as an unprivileged guest in a fresh Bash process in `/work`, with a two-minute timeout and 32 KiB of combined output. Files persist on the project disk. **Allow this session** authorizes further commands across chats until you leave that project. Closing the project or revoking access stops the VM. The receiver permits one open project at a time.

## Codex and chat privacy

The receiver launches [Codex app-server](https://developers.openai.com/codex/app-server/) over stdio, using the CLI's managed ChatGPT sign-in. Clients can spend your plan allowance. Nyanex does not measure or guarantee any savings. Only pair devices you trust. Prompts, pasted images you send, relevant project data and tool results including viewed images go to OpenAI.

The receiver checks the pinned TLS device and project approval before opening chat. It accepts a small set of Nyanex actions. It creates ephemeral Codex threads, requires confirmation of isolated dynamic tools and exposes a project VM shell and an image viewer. It never offers clients a general Codex RPC proxy, cloud history browser, host shell or account credentials. Experimental CLI protocol changes may require an update.

The receiver keeps per-project transcripts, including command output, in `$XDG_CONFIG_HOME/nyanex/host/chats/<project-id>.json` (normally under `~/.config`). It keeps originals and previews in the adjacent `<project-id>.images` directory. Treat these files and backups as sensitive. The sidebar lists only that project's Nyanex chats. The receiver stores a bounded recap alongside the transcript, separate from the guest filesystem and personal Codex history. It extracts the initial request, selected notes, recent exchanges and tool outcomes locally without another model request. The paired client gets the selected conversation through the receiver.

Switching chats, changing models or reconnecting starts a fresh ephemeral thread on the next send. Nyanex includes up to 64,000 bytes of recent user and assistant messages and a recap of older or compacted material when needed. This context goes to OpenAI with the next request. Recaps can omit details. The original transcript remains readable. Raw tool output and reasoning are excluded from replay. The UI shows reasoning summaries only when Codex supplies them.

## Legacy terminal modes

Use `NYANEX_AGENT=plan` on the receiver to opt into the old separate plan registration and guest Codex terminal. Run `NYANEX_AGENT=plan nyanex codex-login` for that mode. `nyanex codex-logout` revokes only the legacy grant. The default desktop leaves existing grants alone. Claude Code remains available through `NYANEX_AGENT=claude`. Both terminal modes use `nyanex connect` on the client.

## Prepare the receiver VM

On the receiver panel, press **w** when prompted. Nyanex checks KVM, invokes the system package installer on CachyOS/Arch or Debian/Ubuntu, verifies the Ubuntu signing key and image checksum, and prepares the VM. Your system may prompt for a sudo password. You can also run `nyanex setup-worker` from your terminal. The manual equivalent follows.

Use a Linux x86-64 PC with hardware virtualization enabled, writable `/dev/kvm` access for your user, a user systemd manager, cgroup v2 CPU/memory/pid controllers, and user-service mount namespaces. Install `qemu-system-x86_64` with KVM, PC firmware and user-mode networking (slirp), `qemu-img`, `xorriso`, `ip`, and `wireguard-tools`. Run Nyanex as your normal user.

1. Check the receiver Codex sign-in as above. For Claude Code instead, export `NYANEX_AGENT=claude` before setup, refresh and hosting. Install native Claude Code on the receiver and sign in with `claude auth login --claudeai`.
2. Download **noble-server-cloudimg-amd64.img** and verify the signed checksums before importing it. The input is a bootable Ubuntu 24.04 cloud disk with cloud-init and a virtual size up to 8 GiB. [Ubuntu images](https://cloud-images.ubuntu.com/noble/current/) · [Verify a cloud image](https://ubuntu.com/docs/public-images/public-images-how-to/verify-image-checksum/)
3. Run `nyanex prepare /path/to/noble-server-cloudimg-amd64.img`. It stores a private base disk and a read-only bootstrapping CD containing the selected CLI and guest helper. Projects share those two files. Each gets its own sparse writable overlay. Preparation does not boot a VM.
4. Start `nyanex host` after joining your ZeroTier network. The panel displays missing worker prerequisites and still permits pairing. If a launch fails, select its project for the error and inspect `projects/<id>/boot.log` in the host state directory. Each launch keeps up to 128 KiB of VM diagnostics in that log.

### Optional Claude Code account access

With `NYANEX_AGENT=claude`, the receiver uses your **existing Claude subscription sign-in**. A host-side gateway reads the current access credential from Claude Code’s Linux file profile for each model request. It honors `CLAUDE_CONFIG_DIR`. The VM receives a random, session-scoped gateway credential. The gateway forwards only Claude Messages and token-count requests to Anthropic over HTTPS. The guest cannot refresh your account, read its host file, or use it after disconnect. Approved clients can consume your account allowance.

Claude Code on the host owns login renewal. If the provider reports an expired login, open the host CLI to renew it and retry. Keyring-only and enterprise-managed profiles are outside the current implementation. Fresh guest profiles skip the account onboarding wizard. The native UI may label the inference endpoint “Claude API” because it connects through the local gateway. Nyanex does not ask for an API key or a setup token.

## Connect over ZeroTier

1. Create a **private network** in ZeroTier Central and enable managed IPv4 assignment. Install and start ZeroTier One on the server, then run `sudo zerotier-cli join NETWORK_ID`. Use the 16-digit network ID. Authorize the server in Central.
2. Run `nyanex host`. It selects the only joined private network or lets you choose among several. To select explicitly, run `nyanex host --zerotier NETWORK_ID`. Press **p** in the server panel and copy its network ID, address and fingerprint to the client through a trusted channel.
3. On NixOS, add the configuration below, replace the placeholder with your network ID, and run `sudo nixos-rebuild switch`. Authorize this device in Central too.
4. Run `nyanex` on the client. On first launch, enter the values from the server. Setup saves the profile and opens Projects. Future launches open Projects directly. Approve the device and project in the server panel. Use `nyanex doctor` for connection diagnostics.

```nix
services.zerotierone = {
  enable = true;
  joinNetworks = [ "NETWORK_ID" ];
};
```

Permit TCP 7443 on the server’s selected ZeroTier interface in its local firewall. No router port forward is needed. Both endpoints bind their Nyanex sockets to the selected overlay interface. Nyanex may ask for sudo to read membership via `zerotier-cli -j listnetworks`. Run Nyanex itself as your usual user. [ZeroTier CLI](https://docs.zerotier.com/cli/) · [NixOS ZeroTier module](https://github.com/NixOS/nixpkgs/blob/nixos-26.05/nixos/modules/services/networking/zerotierone.nix)

## Connect over WireGuard

The receiver needs a reachable UDP endpoint. If your router has public IPv4, forward **UDP 51820** to the receiver PC. With reachable IPv6, permit that UDP port in the firewall and enter an endpoint such as `[2001:db8::2]:51820`. With IPv4 CGNAT and no reachable IPv6, this direct setup needs another reachable endpoint.

**On the receiver**

Run `nyanex init`. It generates the receiver WireGuard profile and prints two public values: its VPN public key and the Nyanex receiver fingerprint. Transfer those values through a trusted channel. Follow the printed profile installation steps. Permit UDP 51820 on the external interface and TCP 7443 on the **nyanex** WireGuard interface. Only UDP 51820 needs a router port forward.

**On the client**

Run `nyanex setup --wireguard`. It prompts for the receiver endpoint, its two public values, and this client’s tunnel address. Assign a unique address from `10.77.0.2` through `10.77.0.254` per device. The wizard generates the private profile locally and prints the exact `nyanex add-peer` command to run on the receiver.

Install the updated receiver profile and apply its peer changes as printed. Install the private client profile at `/etc/wireguard/nyanex.conf` with mode 0600. On NixOS, add the following to your system configuration and run `sudo nixos-rebuild switch`:

```nix
networking.wg-quick.interfaces.nyanex.configFile = "/etc/wireguard/nyanex.conf";
environment.systemPackages = [ pkgs.iproute2 pkgs.wireguard-tools ];
```

Use the quoted runtime path so the private key stays out of the Nix store. Only traffic for `10.77.0.1/32` uses this client tunnel. The receiver listens on `10.77.0.1:7443` bound to the verified WireGuard interface. [WireGuard quick start](https://www.wireguard.com/quickstart/) · [NixOS wg-quick module](https://github.com/NixOS/nixpkgs/blob/nixos-26.05/nixos/modules/services/networking/wg-quick.nix)

**Test from the other network**

Run `nyanex doctor`. It checks the WireGuard interface and route, opens a TCP connection, checks the pinned TLS identity, and reports device approval. For a handshake timestamp that requires root, use `sudo wg show nyanex latest-handshakes` after probing.

| Result | What to check |
| --- | --- |
| Interface or route missing | Bring up the client profile and check its AllowedIPs and address. |
| No handshake after probing | Check the receiver’s public endpoint, UDP firewall/forward and the public keys installed at both ends. |
| Handshake works, TCP fails | Start the receiver with `nyanex host --wireguard` and allow 7443 on its tunnel interface. |
| Fingerprint mismatch | Compare with `nyanex init` directly on the receiver. Reconfigure the client only after verifying the identity. |
| Ready for first pairing | Run `nyanex` and approve its displayed fingerprint locally. |

## Using the legacy terminal

The receiver lists devices and projects. **a** approves a pending item, **r** denies or revokes it, **s** stops a selected running VM, and **q** exits. Device revocation also revokes its projects. Approvals are saved atomically. A remote device has access only to its approved projects. The admin panel has no network endpoint.

On the client, **n** requests an empty project and **Enter** opens an approved one. The VM stays warm for the entire attachment, including time spent thinking between prompts. **Ctrl+C** goes to the CLI. **Ctrl+]** returns to the project picker and stops the VM. Exiting the CLI, disconnecting, revoking access, and closing the receiver also stop it. A heartbeat detects silent network loss. A separate local socket ties the VM supervisor to the receiver process so a receiver crash releases the worker.

Files and transcripts live on the project disk. Reopening a project resumes the selected CLI’s latest local transcript. Switching providers preserves the same guest disk, so both CLIs can read its files. Use different projects for separate trust boundaries. A clean exit produces a bounded view of the project's text files, available with `nyanex review PROJECT_ID`. New projects start empty. You can clone an existing repository with Git over HTTPS.

## Resource and isolation boundaries

| Resource | Current limit |
| --- | --- |
| Running VMs | One across the receiver. Zero while the panel is idle. |
| CPU | One virtual CPU and a systemd CPU quota of 100% of one core. |
| Memory | 1280 MiB guest RAM, 1856 MiB for the worker service including QEMU, zero cgroup swap. |
| Processes | 64 host tasks in the worker service. Guest processes share the VM’s CPU and RAM. |
| Disk | 8 GiB of virtual disk per project. Sparse overlays grow with writes and have additional qcow2 metadata. |
| Network | Restricted QEMU user-mode networking with no network forwards. The guest reaches its inference gateway over a separate stream on the private virtio port. |

The receiver panel samples cgroup CPU and memory plus allocated project disk blocks while the VM runs. Selecting a stopped project also shows its allocated disk space. The project guest has its own unprivileged user. In legacy plan mode, guest Codex uses workspace-write with on-request approvals. The guest AppArmor profile allows the bundled Bubblewrap helper on the read-only CD to create user namespaces. Claude project skills live in `/work/.claude/skills/<name>/SKILL.md` and can be invoked with `/<name>`. Their scripts run inside the project VM with its existing resource and network limits. Project settings and hooks can run code as the guest user. The VM enforces filesystem isolation from the host and restricts network access to inference and GitHub HTTPS. Nyanex supplies no host MCP configuration. TTY drawing passes through a filter that drops clipboard writes, hyperlinks, title changes and terminal queries.

The hypervisor runs unprivileged in a systemd service with hidden home directories and explicit mounts for its executable, VM media, project disk directory and control sockets. It checks the applied CPU, memory, swap and task limits before launching QEMU. Missing KVM or unenforceable resource controls cause launch to fail. A hypervisor or host-kernel vulnerability remains a residual risk.

Private host and client state live under `$XDG_CONFIG_HOME/nyanex` (normally `~/.config/nyanex`). Keep the host image directory and project overlays together when backing up with the receiver stopped. On project open, the server checks the launcher, selected CLI package and guest configuration against the tool CD and automatically replaces stale media. Restart the server after updating Nyanex. Use `nyanex refresh` for an explicit rebuild. The base disk and project overlays keep their contents. The first boot with the new CD updates cloud-init to install the guest Bubblewrap profile.

## Verification

Run `scripts/check` for the same checks as CI. Install rustfmt, Clippy and xorriso to exercise the full suite. Set `NYANEX_TEST_CODEX=1` to additionally check the installed app server with a disposable empty profile and no inference. The chat lifecycle test uses TLS, WebSockets and a simulated app server. In `desktop/`, run `cargo fmt --check` and `cargo build --locked`. The opt-in `NYANEX_LIVE_CODEX=1 go test -count=1 ./cmd/nyanex -run ^TestLiveEphemeral$` spends one short signed-in turn and checks that a fresh Codex process cannot resume it. Add `NYANEX_TEST_COMPACT=1` to that live test to also request native compaction. A complete VM turn and off-site networking require deployment verification.

## GitHub access inside projects

Guest commands can clone, fetch and push over HTTPS. For public repositories, use `git clone https://github.com/OWNER/REPO.git`. The tool CD includes the GitHub CLI. Git commit names and email addresses are configured separately from GitHub authentication.

The desktop shell runs non-interactive commands. Keep credentials out of prompts, commands and output. Commands are saved in the transcript and can be sent to the model. Treat any credential available to the VM as accessible to code in that project. The legacy interactive client also supports copying a GitHub device code with `Ctrl+\` on terminals that support OSC 52.

The worker tunnels HTTPS to GitHub, its API and selected GitHub content hosts. TLS terminates at GitHub. Git SSH, arbitrary domains, package registries and external Git LFS storage are outside this transport.

## Standalone desktop updates

The standalone desktop registers a per-user launcher when `rofi` or `rofi-wayland` is on PATH. It writes `applications/nyanex.desktop` and `nyanex/rofi-cat.png` under `$XDG_DATA_HOME` (default `~/.local/share`). Open Rofi in `drun` mode with icons enabled. Existing launchers are preserved. Set `NYANEX_NO_ROFI=1` to opt out. If you move the executable, remove the generated desktop entry and launch the new copy.

The bundled desktop checks for a signed update on connection and once per minute. Finish active turns and clear unsent drafts before clicking **Update available**. The previous executable is saved alongside the new one with a `.previous` suffix. Install in a writable directory outside the Nix store. The bundled loader looks for drivers under `/run/opengl-driver` on NixOS and requires an executable user cache directory.

### Building a standalone desktop

Use a Linux x86-64 machine with the desktop build tools, curl, sha256sum, bsdtar, flock and zip. Choose a positive build number higher than your last release. The first command builds locally. The second signs and offers the file to all approved Linux x86-64 clients on **your receiver**. It does not upload a GitHub release.

```sh
scripts/build-desktop-release 10
bin/desktop/nyanex publish 10 bin/releases/10/nyanex-linux-amd64
```

Clients check the signature against the paired receiver, then verify the size and SHA-256. Installing an update runs the receiver’s chosen code on the client. Only accept updates from a receiver you trust. Restart the receiver separately when its own code changes.

The runtime dependencies are pinned in [desktop-runtime.lock](../scripts/desktop-runtime.lock). The updater accepts files up to 64 MiB. See [third-party notices](../THIRD_PARTY.md) before distributing binaries. The legacy `scripts/build-client-release` writes Go-only executables to `bin/terminal-releases`.
