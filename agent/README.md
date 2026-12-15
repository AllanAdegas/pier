English | [Português](README.pt-BR.md)

# Pier metrics agent (experiment)

A small Linux process that writes host CPU, memory, swap, load, uptime and disk readings to `/run/pier-agent/metrics-v1.json`. Pier can read that file over its existing SSH connection. See the [protocol](protocol/v1/README.md) for the file format and the panel settings.

This is a lab prototype. Pier does not build, ship, install or start it, and the panel does not need Rust. An equivalent Go collector in `tools/metricsagent/` exists only for comparison.

## Security

- Runs as a dedicated user and refuses to start as root. It needs no capabilities, Docker access or Pier credentials.
- Opens no network port and accepts no commands.
- The output directory must already exist, belong to that user and give no write access to the group and no access to others (`0750`). The file is `0640`, so give the SSH user the same group to let it read.
- Only one process can write at a time. Each publication replaces the whole file.

## Settings

| Variable | Default | Meaning |
|---|---|---|
| `PIER_AGENT_DATA_DIR` | `/data/pier` | Absolute path whose filesystem is measured. It must match the server's data directory in Pier. |
| `PIER_AGENT_INTERVAL_MS` | `5000` | Time between readings, from 250 to 10000. |

## Build and test

`rust-toolchain.toml` pins Rust and both Linux targets. The linker comes with the toolchain.

```sh
cd agent
cargo fmt --check
cargo clippy --locked --all-targets -- -D warnings
cargo test --locked
cargo build --release --locked --target aarch64-unknown-linux-musl
cargo build --release --locked --target x86_64-unknown-linux-musl
```

## Lab

With the release binary built for your Docker architecture and the `nginx:alpine` image already present, the lab compares the Rust agent, the Go agent and the commands Pier runs today. Containers have no network, no capabilities and a read-only filesystem.

```sh
sh agent/lab.sh
PIER_AGENT_INTERVAL_MS=250 SAMPLES=100 sh agent/lab.sh
```
