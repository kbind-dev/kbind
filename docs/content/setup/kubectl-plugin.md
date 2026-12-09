---
description: >
  Install and use the kubectl bind plugin.
---

# kubectl bind Plugin

The `kubectl bind` plugin is the command-line interface for interacting with kbind services. It connects to remote service providers, browses their catalogs, and binds APIs into your cluster.

## Installation

=== "Krew"

    Install [Krew](https://krew.sigs.k8s.io/docs/user-guide/setup/install/) first, then add the project's [custom plugin index](https://github.com/kbind-dev/krew-index) and install the v2 plugin:

    ```bash
    kubectl krew index add kbind https://github.com/kbind-dev/krew-index.git
    kubectl krew install kbind/bind
    kubectl bind --version
    ```

    This installs the released v2 CLI from the kbind index. For an existing v0.x installation, see [Moving from 0.x](../usage/migration.md) before migrating your deployments.

=== "Manual Build"

    To build the development version from source, use the Go version declared in `go.mod`:

    ```bash
    git clone https://github.com/kbind-dev/kbind.git
    cd kbind
    make bind
    mkdir -p "$HOME/.local/bin"
    install -m 0755 bin/bind "$HOME/.local/bin/kubectl-bind"
    export PATH="$HOME/.local/bin:$PATH"
    kubectl bind --help
    ```

    Keep `$HOME/.local/bin` on your shell's `PATH`. Installing the build output as `kubectl-bind` makes it available as `kubectl bind`.

=== "Binary Download"

    Published CLI archives and checksums are available on the [releases page](https://github.com/kbind-dev/kbind/releases). Choose a v2 release for your operating system and architecture. Verify its checksum before extracting the archive.

    After extracting an archive for your operating system and architecture, install its `kubectl-bind` binary:

    ```bash
    mkdir -p "$HOME/.local/bin"
    install -m 0755 kubectl-bind "$HOME/.local/bin/kubectl-bind"
    export PATH="$HOME/.local/bin:$PATH"
    ```

## Basic Usage

With the [v2 konnector installed](helm.md) in your consumer cluster:

```bash
kubectl bind login https://my-kube-bind-server.example.com
kubectl bind catalog
kubectl bind export widgets --kubeconfig=./consumer.kubeconfig --install-konnector=false
kubectl --kubeconfig=./consumer.kubeconfig get connections,clusterbindings
```

Replace `widgets` with an Export from the catalog. To use the Web UI, open the provider URL in your browser. In v2, binding uses `export <name>` rather than bare `kubectl bind`.

See the [CLI reference](../reference/cli/index.md) for all commands and the [catalog guide](../usage/catalog.md) for sessions, credentials, and bundle handling.

## Quick Start

1. Install the v2 plugin using **Krew** or **Binary Download** above. For development, use **Manual Build**.
2. Install the consumer konnector using the [Helm guide](helm.md).
3. Log in to your provider with `kubectl bind login <server-url>`.
4. Browse with `kubectl bind catalog` and bind an Export with `kubectl bind export <name>`.

For a local example, follow the [Quickstart Guide](quickstart.md).
