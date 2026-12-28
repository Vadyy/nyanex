# Nyanex

A Linux desktop client for running Codex on another machine. Chat from your laptop while your desktop does the work.

![Nyanex showing an example chat about building a cat girl desktop companion](docs/chat.png)

The receiver keeps your Codex login and chat history. Each project gets its own Linux VM for commands. You can read the commands before approving them, then expand them to see the output.

## Try it locally

You’ll need [Go, Rust and the Linux build dependencies](docs/guide.md#build-and-run), plus Codex CLI signed in with ChatGPT.

```sh
scripts/build-desktop
bin/desktop/nyanex init
bin/desktop/nyanex host --local
```

In another terminal, run `bin/desktop/nyanex`. Choose **This computer**, paste the fingerprint from `init`, then approve the device and project on the receiver. You can chat right away. Press **w** on the receiver to set up the VM for commands.

Only pair devices you trust. They can use your plan allowance. Prompts, relevant files and command results go to OpenAI.

[Setup guide](docs/guide.md) · [ZeroTier](docs/guide.md#connect-over-zerotier) · [WireGuard](docs/guide.md#connect-over-wireguard) · [MIT license](LICENSE)
