# Changelog

## [2.2.0](https://github.com/smartcontractkit/chainlink-ccip-solana/compare/contracts/v2.1.1...contracts/v2.2.0) (2026-12-30)


### Features

* [Nonevm-6967] Add fields to "allowed offramp" PDA. ([#67](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/67)) ([d076e37](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/d076e3733e5a2b8d0998f2de72ff0320d4d7449b))
* Add custom heap allocator to all programs ([#74](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/74)) ([999b523](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/999b52395a342cd7edb7c922826c34461c5a8e7c))
* Add integration test for large heap PTT ([#81](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/81)) ([48e637c](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/48e637cf2d293a0b41f36cf6a5b0b8650e28df16))
* Relax price updates for 1.6, add address validation for 2.0 ([#83](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/83)) ([903be18](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/903be18951e47514e9b7db8f2ab34229a85b2585))
* Update invariants with address validation changes ([#88](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/88)) ([da99f16](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/da99f16959f4004f58f8e1789d1924d5eb592f43))


### Bug Fixes

* Accept zero-address CCV as lane-default marker ([#69](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/69)) ([86b594e](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/86b594eb3768a550cee5d4e698d1a2f92366e89e))
* return permanentError for get ccv message and stop executor retry ([#70](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/70)) ([8eb3361](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/8eb33618938a5c1c5ddea2ae23ad1bdbca857401))
* **tooling:** change some types to match onchain + update some defaults ([#61](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/61)) ([11093f1](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/11093f1ccd2cec07639a2e11bb78bf6391966f48))

## [2.1.1](https://github.com/smartcontractkit/chainlink-ccip-solana/compare/contracts/v2.1.0...contracts/v2.1.1) (2026-12-01)


### Bug Fixes

* **deployment:** verify build ([#27](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/27)) ([bc75b34](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/bc75b34705d3d2944fa7c2b9437201b254bfb947))
* **offramp:** sender encoding for legacy receivers ([#42](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/42)) ([f0d1ced](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/f0d1cedeade66cb22522e35f9c07a1fc916a655a))

## [2.1.0](https://github.com/smartcontractkit/chainlink-ccip-solana/compare/contracts/v2.0.2...contracts/v2.1.0) (2026-11-13)


### Features

* **contracts:** fee-quoter: Add Canton support ([#14](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/14)) ([1619109](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/1619109179ce2b5077c5876b61511e5aa21a38cd))

## [2.0.2](https://github.com/smartcontractkit/chainlink-ccip-solana/compare/contracts/v2.0.1...contracts/v2.0.2) (2026-11-12)


### Bug Fixes

* retrieve Burn/Mint multisig mint authority from resolver ([#8](https://github.com/smartcontractkit/chainlink-ccip-solana/issues/8)) ([cee4159](https://github.com/smartcontractkit/chainlink-ccip-solana/commit/cee41599ca64625b3164c42d5442f12419cd8e4b))
