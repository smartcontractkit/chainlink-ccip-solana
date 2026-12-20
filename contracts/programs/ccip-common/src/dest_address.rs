//! Destination-chain address checks for the 2.0 send path that go beyond the lane's
//! `address_bytes_length` width check.
//!
//! Only some chain families have such checks. Every other family, including any family added
//! after this program was deployed, passes here and relies on the width check alone, which is
//! also all the EVM OnRamp does.
use anchor_lang::prelude::*;

use crate::{CommonCcipError, CHAIN_FAMILY_SELECTOR_CANTON};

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
    match (u32::from_be_bytes(chain_family_selector), kind) {
        (CHAIN_FAMILY_SELECTOR_CANTON, _) => validate_canton_address(address),
        _ => Ok(()),
    }
}

/// A Canton address is a 32-byte hash (of a party ID for receivers, of an instance ID for
/// contracts) and has no precompile space, so it only needs to be non-zero.
pub fn validate_canton_address(address: &[u8]) -> Result<()> {
    require_eq!(address.len(), 32, CommonCcipError::InvalidCantonAddress);
    require!(
        address.iter().any(|b| *b != 0),
        CommonCcipError::InvalidCantonAddress
    );

    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::CHAIN_FAMILY_SELECTOR_EVM;

    const ALL_KINDS: [DestAddressKind; 3] = [
        DestAddressKind::Receiver,
        DestAddressKind::TokenReceiver,
        DestAddressKind::DestToken,
    ];

    #[test]
    fn validate_canton_address_accepts_nonzero_32_bytes() {
        let mut addr = [0u8; 32];
        addr[31] = 1;
        validate_canton_address(&addr).unwrap();
    }

    #[test]
    fn validate_canton_address_rejects_zero_address() {
        assert_eq!(
            validate_canton_address(&[0u8; 32]).unwrap_err(),
            CommonCcipError::InvalidCantonAddress.into()
        );
    }

    #[test]
    fn validate_canton_address_rejects_wrong_len() {
        assert_eq!(
            validate_canton_address(&[1u8; 20]).unwrap_err(),
            CommonCcipError::InvalidCantonAddress.into()
        );
    }

    #[test]
    fn canton_family_validates_every_address_kind() {
        let canton = CHAIN_FAMILY_SELECTOR_CANTON.to_be_bytes();
        for kind in ALL_KINDS {
            validate_family_dest_address(canton, kind, &[1u8; 32]).unwrap();
            assert_eq!(
                validate_family_dest_address(canton, kind, &[0u8; 32]).unwrap_err(),
                CommonCcipError::InvalidCantonAddress.into()
            );
        }
    }

    #[test]
    fn families_without_specific_checks_pass() {
        let unknown_family = 0xdeadbeef_u32.to_be_bytes();
        let evm = CHAIN_FAMILY_SELECTOR_EVM.to_be_bytes();
        for family in [unknown_family, evm] {
            for kind in ALL_KINDS {
                validate_family_dest_address(family, kind, &[0u8; 32]).unwrap();
                validate_family_dest_address(family, kind, &[]).unwrap();
            }
        }
    }
}
