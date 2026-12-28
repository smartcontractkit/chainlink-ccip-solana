//! Destination-chain address checks for the 2.0 send path that go beyond the lane's
//! `address_bytes_length` width check.
//!
//! Only some chain families have such checks. Every other family, including any family added
//! after this program was deployed, passes here and relies on the width check alone, which is
//! also all the EVM OnRamp does.
use anchor_lang::prelude::*;

use crate::{CommonCcipError, CHAIN_FAMILY_SELECTOR_STELLAR};

const STELLAR_STRKEY_LEN: usize = 56;
// Strkey version bytes, encoded as the leading `G` (account) and `C` (contract).
const STELLAR_ACCOUNT_VERSION: u8 = 6 << 3;
const STELLAR_CONTRACT_VERSION: u8 = 2 << 3;

/// The role an address plays in an outbound message.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum DestAddressKind {
    Receiver,
    TokenReceiver,
    DestToken,
}

/// Validates `address`, already normalized to the lane's width, against the rules of the
/// destination chain family.
pub fn validate_family_dest_address(
    chain_family_selector: [u8; 4],
    kind: DestAddressKind,
    address: &[u8],
) -> Result<()> {
    match u32::from_be_bytes(chain_family_selector) {
        CHAIN_FAMILY_SELECTOR_STELLAR => {
            validate_stellar_address(address, kind == DestAddressKind::DestToken)
        }
        _ => Ok(()),
    }
}

/// A Stellar address is its ASCII strkey: base32 of the version byte, the 32-byte key and a
/// little-endian CRC16-XModem of both. Tokens are always contracts, hence `contract_only`.
pub fn validate_stellar_address(address: &[u8], contract_only: bool) -> Result<()> {
    require_eq!(
        address.len(),
        STELLAR_STRKEY_LEN,
        CommonCcipError::InvalidStellarAddress
    );

    let decoded = decode_stellar_base32(address)?;
    let (body, checksum) = decoded.split_at(33);
    require_eq!(
        crc16_xmodem(body),
        u16::from_le_bytes([checksum[0], checksum[1]]),
        CommonCcipError::InvalidStellarAddress
    );

    let (version, key) = (body[0], &body[1..]);
    require!(
        version == STELLAR_CONTRACT_VERSION
            || (!contract_only && version == STELLAR_ACCOUNT_VERSION),
        CommonCcipError::InvalidStellarAddress
    );
    require!(
        key.iter().any(|b| *b != 0),
        CommonCcipError::InvalidStellarAddress
    );

    Ok(())
}

// RFC 4648 base32 without padding; the input length is already checked.
fn decode_stellar_base32(encoded: &[u8]) -> Result<[u8; 35]> {
    let mut decoded = [0u8; 35];
    let mut buffer: u16 = 0;
    let mut bits = 0;
    let mut out = 0;
    for &c in encoded {
        let value = match c {
            b'A'..=b'Z' => c - b'A',
            b'2'..=b'7' => c - b'2' + 26,
            _ => return Err(CommonCcipError::InvalidStellarAddress.into()),
        };
        buffer = (buffer << 5) | u16::from(value);
        bits += 5;
        if bits >= 8 {
            bits -= 8;
            // SAFETY: `buffer` holds `bits + 8` bits here, so the shifted value fits in a u8.
            decoded[out] = (buffer >> bits) as u8;
            buffer &= (1 << bits) - 1;
            out += 1;
        }
    }
    Ok(decoded)
}

fn crc16_xmodem(data: &[u8]) -> u16 {
    data.iter().fold(0, |crc, &byte| {
        (0..8).fold(crc ^ (u16::from(byte) << 8), |crc, _| {
            if crc & 0x8000 != 0 {
                (crc << 1) ^ 0x1021
            } else {
                crc << 1
            }
        })
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{CHAIN_FAMILY_SELECTOR_CANTON, CHAIN_FAMILY_SELECTOR_EVM};

    const ALL_KINDS: [DestAddressKind; 3] = [
        DestAddressKind::Receiver,
        DestAddressKind::TokenReceiver,
        DestAddressKind::DestToken,
    ];

    // Key 0x01..=0x20 under each strkey version.
    const STELLAR_CONTRACT: &[u8] = b"CAAQEAYEAUDAOCAJBIFQYDIOB4IBCEQTCQKRMFYYDENBWHA5DYPSBFLM";
    const STELLAR_ACCOUNT: &[u8] = b"GAAQEAYEAUDAOCAJBIFQYDIOB4IBCEQTCQKRMFYYDENBWHA5DYPSABOV";

    fn assert_invalid_stellar(address: &[u8], contract_only: bool) {
        assert_eq!(
            validate_stellar_address(address, contract_only).unwrap_err(),
            CommonCcipError::InvalidStellarAddress.into()
        );
    }

    #[test]
    fn validate_stellar_address_accepts_contract() {
        validate_stellar_address(STELLAR_CONTRACT, true).unwrap();
        validate_stellar_address(STELLAR_CONTRACT, false).unwrap();
        // chainlink-stellar's NO_EXECUTION_STRKEY.
        validate_stellar_address(
            b"CDV2KF6SAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAEJ6",
            true,
        )
        .unwrap();
    }

    #[test]
    fn validate_stellar_address_accepts_account_unless_contract_only() {
        validate_stellar_address(STELLAR_ACCOUNT, false).unwrap();
        assert_invalid_stellar(STELLAR_ACCOUNT, true);
    }

    #[test]
    fn validate_stellar_address_rejects_zero_key() {
        assert_invalid_stellar(
            b"GAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAWHF",
            false,
        );
        assert_invalid_stellar(
            b"CAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAABSC4",
            false,
        );
    }

    #[test]
    fn validate_stellar_address_rejects_other_versions() {
        // Secret seed and pre-auth tx strkeys with valid checksums.
        assert_invalid_stellar(
            b"SAAQEAYEAUDAOCAJBIFQYDIOB4IBCEQTCQKRMFYYDENBWHA5DYPSBF5K",
            false,
        );
        assert_invalid_stellar(
            b"TAAQEAYEAUDAOCAJBIFQYDIOB4IBCEQTCQKRMFYYDENBWHA5DYPSB44E",
            false,
        );
    }

    #[test]
    fn validate_stellar_address_rejects_bad_checksum() {
        let mut addr = STELLAR_CONTRACT.to_vec();
        addr[55] = b'A';
        assert_invalid_stellar(&addr, false);
    }

    #[test]
    fn validate_stellar_address_rejects_non_alphabet_chars() {
        assert_invalid_stellar(&STELLAR_CONTRACT.to_ascii_lowercase(), false);
        for c in [b'1', b'8', b'='] {
            let mut addr = STELLAR_CONTRACT.to_vec();
            addr[10] = c;
            assert_invalid_stellar(&addr, false);
        }
    }

    #[test]
    fn validate_stellar_address_rejects_wrong_len() {
        assert_invalid_stellar(&[1u8; 32], false);
        assert_invalid_stellar(&STELLAR_CONTRACT[..55], false);
        assert_invalid_stellar(&[STELLAR_CONTRACT, b"A"].concat(), false);
    }

    #[test]
    fn stellar_family_accepts_accounts_except_as_dest_token() {
        let stellar = CHAIN_FAMILY_SELECTOR_STELLAR.to_be_bytes();
        for kind in ALL_KINDS {
            validate_family_dest_address(stellar, kind, STELLAR_CONTRACT).unwrap();
        }
        for kind in [DestAddressKind::Receiver, DestAddressKind::TokenReceiver] {
            validate_family_dest_address(stellar, kind, STELLAR_ACCOUNT).unwrap();
        }
        assert_eq!(
            validate_family_dest_address(stellar, DestAddressKind::DestToken, STELLAR_ACCOUNT)
                .unwrap_err(),
            CommonCcipError::InvalidStellarAddress.into()
        );
    }

    #[test]
    fn stellar_family_rejects_raw_keys_padded_to_lane_width() {
        // A raw 32-byte key that the sender zero-padded to the 56-byte lane width.
        let mut padded = [0u8; 56];
        padded[24..].copy_from_slice(&[1u8; 32]);
        let stellar = CHAIN_FAMILY_SELECTOR_STELLAR.to_be_bytes();
        for kind in ALL_KINDS {
            assert_eq!(
                validate_family_dest_address(stellar, kind, &padded).unwrap_err(),
                CommonCcipError::InvalidStellarAddress.into()
            );
        }
    }

    #[test]
    fn families_without_specific_checks_pass() {
        let unknown_family = 0xdeadbeef_u32.to_be_bytes();
        let evm = CHAIN_FAMILY_SELECTOR_EVM.to_be_bytes();
        let canton = CHAIN_FAMILY_SELECTOR_CANTON.to_be_bytes();
        for family in [unknown_family, evm, canton] {
            for kind in ALL_KINDS {
                validate_family_dest_address(family, kind, &[0u8; 32]).unwrap();
                validate_family_dest_address(family, kind, &[]).unwrap();
            }
        }
    }
}
