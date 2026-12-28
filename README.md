# Nyanex

A Linux desktop client for running Codex on another machine. (Or, share your codex sub with friends)

![Nyanex showing an example chat about building a cat girl desktop companion](docs/chat.png)

Each project gets its own Linux VM for commands.

## Try it locally

You’ll need [Go, Rust and the Linux build dependencies](docs/guide.md#build-and-run).

```sh
scripts/build-desktop
bin/desktop/nyanex init
bin/desktop/nyanex host --local
```

In another terminal, run `bin/desktop/nyanex`. Choose **This computer**, paste the fingerprint from `init`, then approve the device and project on the receiver. You can chat right away. Press **w** on the receiver to set up the VM for commands.

Only pair devices (or friends) you trust.

[Setup guide](docs/guide.md) · [ZeroTier](docs/guide.md#connect-over-zerotier) · [WireGuard](docs/guide.md#connect-over-wireguard) · [MIT license](LICENSE)
