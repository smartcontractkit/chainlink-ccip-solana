# Changelog

## [0.5.0](https://github.com/smartcontractkit/chainlink-ccip-solana/compare/v0.4.0...v0.5.0) (2026-12-30)


### Features

* [Nonevm-6967] Add fields to "allowed offramp" PDA. ([#67](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/67)) ([d076e37](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/d076e3733e5a2b8d0998f2de72ff0320d4d7449b))
* Add custom heap allocator to all programs ([#74](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/74)) ([999b523](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/999b52395a342cd7edb7c922826c34461c5a8e7c))
* Add integration test for large heap PTT ([#81](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/81)) ([48e637c](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/48e637cf2d293a0b41f36cf6a5b0b8650e28df16))
* Relax price updates for 1.6, add address validation for 2.0 ([#83](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/83)) ([903be18](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/903be18951e47514e9b7db8f2ab34229a85b2585))
* **tokenverifier:** add validate-config command ([#82](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/82)) ([024709d](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/024709d7dcb6fe8d9eca070ad9000eeffac24bd4))


### Bug Fixes

* **deployment:** support DeployerKeyOwned handover in Solana committee verifier adapter ([#41](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/41)) ([860f4f4](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/860f4f42cfb61af8dc872837e4f72848c99cec27))
* **deps:** use upstream solana-go ([#79](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/79)) ([e97d516](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/e97d5167b0a5f937be788c829602c70cd0355bab))
* double registration ([#44](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/44)) ([7d19488](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/7d194882e7003b48554ae2323904de31343de345))
* return permanentError for get ccv message and stop executor retry ([#70](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/70)) ([8eb3361](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/8eb33618938a5c1c5ddea2ae23ad1bdbca857401))
* **tooling:** change some types to match onchain + update some defaults ([#61](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/61)) ([11093f1](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/11093f1ccd2cec07639a2e11bb78bf6391966f48))

## [0.4.0](https://github.com/smartcontractkit/chainlink-ccip-solana/compare/v0.3.0...v0.4.0) (2026-12-09)


### Features

* **deployment:** Add changeset to migrate token pool to v2 ([#32](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/32)) ([02de195](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/02de195edeff325dfdce9aebf1ad7800b5500107))
* **deployment:** implement CommitteeVerifierChainDiscovery for Solana ([#36](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/36)) ([3e5a26d](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/3e5a26d322bdbbb0d3d329749278af8207ba43f1))
* **deployment:** support a remote (KMS) Solana signer ([#16](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/16)) ([e9329c3](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/e9329c33a0fea19bc7ba4529a457056d5c0bff78))


### Bug Fixes

* **logpoller:** bump chainlink-solana to keep backfill upper bound ([#57](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/57)) ([0414500](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/0414500670015b97375f2cfa407bd65160b60515))
* skipping executor retry for failed honest attempt ([#43](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/43)) ([84c776b](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/84c776bba178ea98e0981a914e357b229eef7ca9))


### Performance Improvements

* **deps:** use solana-go fork with faster base58 decoding ([#59](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/59)) ([8b3782e](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/8b3782e0bc08f4c39ccaaf82ea8346789db43b83))

## [0.3.0](https://github.com/smartcontractkit/chainlink-ccip-solana/compare/v0.2.0...v0.3.0) (2026-11-23)


### Features

* **contracts:** fee-quoter: Add Canton support ([#14](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/14)) ([1619109](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/1619109179ce2b5077c5876b61511e5aa21a38cd))
* **executor:** report Solana transmitter balance as node_balance ([#7](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/7)) ([9b73245](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/9b732457053b9c7b8b8e62595e62bc23c8a5a2fb))
* **rpc:** wire up rpc history monitor ([#18](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/18)) ([3f5d182](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/3f5d182fe619087bdebaf5f3d388c4248dea9f14))


### Bug Fixes

* flaky rpc that caused BufferAlreadyContainsChunk error ([#29](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/29)) ([4c2b0b4](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/4c2b0b4f22b2006ba0262e81b1f9b93b210f144e))

## 0.2.0 (2026-11-10)


### Features

* emit Solana EncodedLogCollector metrics
* Instrument executor GetCCVSForMessage call missing metrics


### Bug Fixes

* **deployment:** Improve datastore management in cctp
* **transmitter:** remove the buffered exec simulation

## 0.1.0 (2026-11-03)


### ⚠ BREAKING CHANGES

* **deployment:** return MCMS batch ops from committee verifier adapter

### Features

* **deployment:** return MCMS batch ops from committee verifier adapter


### Bug Fixes

* Add changesets for parallel lanes
