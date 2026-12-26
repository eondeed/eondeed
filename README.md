# EonDeed

**Fudan University · Distributed Systems (SOFT620028) · Student ID 25263050046 · 陶莉**

[![Go](https://img.shields.io/github/go-mod/go-version/eondeed/eondeed)](go.mod) [![Protocol v1.1](https://img.shields.io/badge/protocol-v1.1-23558A)](docs/02-协议规格-v1.1.md) [![EonDeed testnet](https://img.shields.io/badge/network-testnet-23558A)](https://explorer.eondeed.com)

[简体中文](README.zh-CN.md) · [Integration guide](https://docs.eondeed.com/en/) · [Website](https://www.eondeed.com) · [Explorer](https://explorer.eondeed.com) · [TypeScript SDK](https://github.com/eondeed/sdk)

EonDeed is developing a general-purpose L1 for real-world assets, starting with warehouse receipts. Its testnet supports registration, payment, issuance, transfer and redemption. All transactions use ML-DSA-44. Account registration and dual-signature receipts also require SLH-DSA-SHA2-128s. The default threshold for a dual-signature receipt is 3,650 days.

## Protocol and design

- Start with the [documentation index](docs/README.md), [technical white paper](docs/whitepaper.md), [roadmap](docs/roadmap.md) and [version notes](docs/releases.md). These documents are in Chinese.
- For the current implementation, see [architecture](docs/core/architecture.md), [conformance tests](docs/core/conformance.md) and [independent verification](docs/core/evidence.md). On-chain redemption alone does not establish physical delivery.
- Review the proposed [asset model](docs/drafts/asset-model.md), [configurable rules](docs/drafts/asset-policies.md) and [mainnet readiness criteria](docs/mainnet/readiness.md). These proposals are not active on the testnet.

To connect an application to the testnet, follow the [integration guide](https://docs.eondeed.com/en/) and use the [TypeScript SDK](https://github.com/eondeed/sdk). You can [claim test coins](https://www.eondeed.com/faucet) and [look up the resulting transaction](https://explorer.eondeed.com). Test coins have no monetary value.

## Repositories

| Repository | Purpose |
| --- | --- |
| This repository | Node (`rwad`), command-line wallet (`rwa`), benchmarks (`rwabench`), explorer backend (`rwascan`), faucet (`rwafaucet`) and local test scripts |
| [docs](https://github.com/eondeed/docs) | Bilingual testnet guides, API reference and operational procedures |
| [explorer](https://github.com/eondeed/explorer) | Frontend for the [block explorer](https://explorer.eondeed.com) |
| [wallet](https://github.com/eondeed/wallet) | Desktop wallet whose backend uses the chain implementation in this repository |
| [web-kit](https://github.com/eondeed/web-kit) | Shared components and translations for the explorer and wallet |
| [sdk](https://github.com/eondeed/sdk) | TypeScript client for querying the chain, signing and sending transactions |

See the [protocol specification](docs/02-协议规格-v1.1.md) and [development notes and directory guide](docs/03-开发方案.md), both in Chinese.

## Run locally

Use the Go toolchain specified in [go.mod](go.mod). The end-to-end scripts also require Bash and OpenSSL. Run these commands from the repository root.

```bash
go build -o bin/ ./cmd/...
go test ./...
bash scripts/m1_e2e.sh
```

`m1_e2e.sh` creates disposable accounts, starts a local node, and checks registration, payments, queries and replay behavior. It removes temporary data on exit. Run `bash scripts/m2_e2e.sh` for warehouse receipts. The multi-node test, `bash scripts/m3_e2e.sh`, also requires Docker and Docker Compose.

Use separate accounts for testing. Keep local keys, passwords and node data out of Git.

## After a protocol change

Keep the SDK and desktop wallet in sync with the chain.

1. Regenerate the SDK test vectors. Copy `internal/sdkvectors/testdata/vectors.json` to `test/vectors.json` in the SDK repository and update the SDK until the tests pass.

   ```bash
   go test ./internal/sdkvectors -update
   ```

2. Run `pnpm pack` in the SDK repository. With Node.js 22 or later, run this script from the chain repository against the resulting tarball. It starts a local node and checks the SDK against the command-line wallet.

   ```bash
   scripts/sdk_e2e.sh /path/to/sdk.tgz
   ```

3. In the wallet repository, update the `chain/` submodule to the new commit. If `internal/doctemplate/templates.json` changed, copy it to the wallet's `src/templates.json` as well.
