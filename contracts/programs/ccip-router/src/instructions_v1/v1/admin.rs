use anchor_lang::prelude::*;
use anchor_spl::token_interface;

use crate::context::UpdateDestChainSelectorConfigNoRealloc;
use crate::events::admin as events;
use crate::state::{CodeVersion, DestChain, RestoreOnAction};
use crate::{
    AcceptOwnership, AddChainSelector, CcipRouterError, DestChainConfig, DestChainState,
    TransferOwnership, UpdateConfigCCIPRouter, UpdateDestChainSelectorConfig, WithdrawBilledFunds,
    MAX_CHAINSTATE_V,
};
use crate::{AddOfframp, AllowedOfframp, RemoveOfframp};

use super::super::interfaces::Admin;
use super::fees::do_billing_transfer;

pub struct Impl;
impl Admin for Impl {
    fn transfer_ownership(
        &self,
        ctx: Context<TransferOwnership>,
        proposed_owner: Pubkey,
    ) -> Result<()> {
        let config = &mut ctx.accounts.config;
        require_keys_neq!(
            proposed_owner,
            Pubkey::default(),
            CcipRouterError::DefaultOwnerProposal
        );

        require_keys_neq!(
            proposed_owner,
            config.owner,
            CcipRouterError::RedundantOwnerProposal
        );
        emit!(events::OwnershipTransferRequested {
            from: config.owner,
            to: proposed_owner,
        });
        config.proposed_owner = proposed_owner;
        Ok(())
    }

    fn accept_ownership(&self, ctx: Context<AcceptOwnership>) -> Result<()> {
        let config = &mut ctx.accounts.config;
        emit!(events::OwnershipTransferred {
            from: config.owner,
            to: config.proposed_owner,
        });
        // NOTE: take() resets proposed_owner to default
        config.owner = std::mem::take(&mut config.proposed_owner);
        Ok(())
    }

    fn set_default_code_version(
        &self,
        ctx: Context<UpdateConfigCCIPRouter>,
        code_version: CodeVersion,
    ) -> Result<()> {
        require_neq!(
            code_version,
            CodeVersion::Default,
            CcipRouterError::InvalidCodeVersion
        );
        ctx.accounts.config.default_code_version = code_version;
        Ok(())
    }

    fn set_link_token_mint(
        &self,
        ctx: Context<UpdateConfigCCIPRouter>,
        link_token_mint: Pubkey,
    ) -> Result<()> {
        ctx.accounts.config.link_token_mint = link_token_mint;
        emit!(events::ConfigSet {
            svm_chain_selector: ctx.accounts.config.svm_chain_selector,
            fee_quoter: ctx.accounts.config.fee_quoter,
            rmn_remote: ctx.accounts.config.rmn_remote,
            link_token_mint: ctx.accounts.config.link_token_mint,
            fee_aggregator: ctx.accounts.config.fee_aggregator,
        });
        Ok(())
    }

    fn update_fee_aggregator(
        &self,
        ctx: Context<UpdateConfigCCIPRouter>,
        fee_aggregator: Pubkey,
    ) -> Result<()> {
        let config = &mut ctx.accounts.config;
        config.fee_aggregator = fee_aggregator;
        emit!(events::ConfigSet {
            svm_chain_selector: config.svm_chain_selector,
            fee_quoter: config.fee_quoter,
            rmn_remote: config.rmn_remote,
            link_token_mint: config.link_token_mint,
            fee_aggregator: config.fee_aggregator,
        });
        Ok(())
    }

    fn update_rmn_remote(
        &self,
        ctx: Context<UpdateConfigCCIPRouter>,
        rmn_remote: Pubkey,
    ) -> Result<()> {
        let config = &mut ctx.accounts.config;
        config.rmn_remote = rmn_remote;
        emit!(events::ConfigSet {
            svm_chain_selector: config.svm_chain_selector,
            fee_quoter: config.fee_quoter,
            rmn_remote: config.rmn_remote,
            link_token_mint: config.link_token_mint,
            fee_aggregator: config.fee_aggregator,
        });
        Ok(())
    }

    fn add_chain_selector(
        &self,
        ctx: Context<AddChainSelector>,
        new_chain_selector: u64,
        dest_chain_config: DestChainConfig,
    ) -> Result<()> {
        // Set dest chain config & state
        let dest_chain_state = &mut ctx.accounts.dest_chain_state;
        validate_dest_chain_config(new_chain_selector, &dest_chain_config)?;
        dest_chain_state.set_inner(DestChain {
            version: MAX_CHAINSTATE_V,
            chain_selector: new_chain_selector,
            state: DestChainState {
                message_number: 0,
                restore_on_action: RestoreOnAction::None,
                message_number_to_restore: 0,
            },
            config: dest_chain_config.clone(),
        });

        emit!(events::DestChainAdded {
            dest_chain_selector: new_chain_selector,
            dest_chain_config,
        });

        Ok(())
    }

    fn update_dest_chain_config(
        &self,
        ctx: Context<UpdateDestChainSelectorConfig>,
        dest_chain_selector: u64,
        dest_chain_config: DestChainConfig,
    ) -> Result<()> {
        validate_dest_chain_config(dest_chain_selector, &dest_chain_config)?;

        ctx.accounts.dest_chain_state.config = dest_chain_config.clone();

        emit!(events::DestChainConfigUpdated {
            dest_chain_selector,
            dest_chain_config,
        });
        Ok(())
    }

    fn bump_ccip_version_for_dest_chain(
        &self,
        ctx: Context<UpdateDestChainSelectorConfigNoRealloc>,
        dest_chain_selector: u64,
    ) -> Result<()> {
        let dest_chain_state = &mut ctx.accounts.dest_chain_state.state;

        let previous_message_number = dest_chain_state.message_number;

        upgrade(dest_chain_state)?;

        emit!(events::CcipVersionForDestChainVersionBumped {
            dest_chain_selector,
            previous_sequence_number: previous_message_number,
            new_sequence_number: dest_chain_state.message_number,
        });

        Ok(())
    }

    fn rollback_ccip_version_for_dest_chain(
        &self,
        ctx: Context<UpdateDestChainSelectorConfigNoRealloc>,
        dest_chain_selector: u64,
    ) -> Result<()> {
        let dest_chain_state = &mut ctx.accounts.dest_chain_state.state;

        let previous_message_number = dest_chain_state.message_number;

        rollback(dest_chain_state)?;

        emit!(events::CcipVersionForDestChainVersionRolledBack {
            dest_chain_selector,
            previous_sequence_number: previous_message_number,
            new_sequence_number: dest_chain_state.message_number,
        });

        Ok(())
    }

    fn add_offramp(
        &self,
        ctx: Context<AddOfframp>,
        source_chain_selector: u64,
        offramp: Pubkey,
    ) -> Result<()> {
        // Stored so that clients can list offramps.
        ctx.accounts.allowed_offramp.set_inner(AllowedOfframp {
            source_chain_selector,
            offramp,
        });

        emit!(events::OfframpAdded {
            source_chain_selector,
            offramp,
        });
        Ok(())
    }

    fn remove_offramp(
        &self,
        ctx: Context<RemoveOfframp>,
        source_chain_selector: u64,
        offramp: Pubkey,
    ) -> Result<()> {
        close_account(
            &ctx.accounts.allowed_offramp.to_account_info(),
            &ctx.accounts.authority.to_account_info(),
        )?;

        emit!(events::OfframpRemoved {
            source_chain_selector,
            offramp,
        });
        Ok(())
    }

    fn update_svm_chain_selector(
        &self,
        ctx: Context<UpdateConfigCCIPRouter>,
        new_chain_selector: u64,
    ) -> Result<()> {
        let config = &mut ctx.accounts.config;

        config.svm_chain_selector = new_chain_selector;

        emit!(events::ConfigSet {
            svm_chain_selector: config.svm_chain_selector,
            fee_quoter: config.fee_quoter,
            rmn_remote: config.rmn_remote,
            link_token_mint: config.link_token_mint,
            fee_aggregator: config.fee_aggregator,
        });

        Ok(())
    }

    fn withdraw_billed_funds(
        &self,
        ctx: Context<WithdrawBilledFunds>,
        transfer_all: bool,
        desired_amount: u64, // if transfer_all is true, this value must be 0
    ) -> Result<()> {
        let transfer = token_interface::TransferChecked {
            from: ctx.accounts.fee_token_accum.to_account_info(),
            to: ctx.accounts.recipient.to_account_info(),
            mint: ctx.accounts.fee_token_mint.to_account_info(),
            authority: ctx.accounts.fee_billing_signer.to_account_info(),
        };

        let amount = if transfer_all {
            require_eq!(
                desired_amount,
                0,
                CcipRouterError::InvalidInputsTransferAllAmount
            );
            require_gt!(
                ctx.accounts.fee_token_accum.amount,
                0,
                CcipRouterError::InsufficientFunds
            );
            ctx.accounts.fee_token_accum.amount
        } else {
            require_gt!(desired_amount, 0, CcipRouterError::InvalidInputsTokenAmount);
            require_gte!(
                ctx.accounts.fee_token_accum.amount,
                desired_amount,
                CcipRouterError::InsufficientFunds
            );
            desired_amount
        };

        do_billing_transfer(
            ctx.accounts.token_program.key(),
            transfer,
            amount,
            ctx.accounts.fee_token_mint.decimals,
            ctx.bumps.fee_billing_signer,
        )
    }
}

/////////////
// Helpers //
/////////////

fn validate_dest_chain_config(dest_chain_selector: u64, _config: &DestChainConfig) -> Result<()> {
    // As of now, the config has very few properties and there is very little to validate yet.
    // This is mainly a placeholder to add validations as that config object grows.
    require_neq!(
        dest_chain_selector,
        0,
        CcipRouterError::InvalidInputsChainSelector
    );
    Ok(())
}

/// Anchor's `close` constraint, which only applies to typed accounts.
fn close_account<'info>(info: &AccountInfo<'info>, destination: &AccountInfo<'info>) -> Result<()> {
    destination.add_lamports(info.lamports())?;
    **info.try_borrow_mut_lamports()? = 0;
    info.assign(&anchor_lang::system_program::ID);
    info.resize(0).map_err(Into::into)
}

/// On upgrade, the message number is reset to 0 and the previous message number is saved for a future rollback.
/// If a rollback has previously occurred, on upgrade the previous message number for the current version is restored
/// instead of resetting to 0.
fn upgrade(dest_chain_state: &mut DestChainState) -> Result<()> {
    let current_msg_nr = dest_chain_state.message_number;

    dest_chain_state.message_number = match dest_chain_state.restore_on_action {
        RestoreOnAction::Upgrade => dest_chain_state.message_number_to_restore,
        _ => 0,
    };
    dest_chain_state.message_number_to_restore = current_msg_nr;

    // restore on next rollback, as msg nr was of the previous CCIP version
    dest_chain_state.restore_on_action = RestoreOnAction::Rollback;

    Ok(())
}

/// On rollback, the message number is restored to the previous version's message number. The current message number
/// for the version being rolled back to is saved for a future upgrade, so it can resume from where it was.
fn rollback(dest_chain_state: &mut DestChainState) -> Result<()> {
    // If there was loss of information, we can't rollback. We support at most 1 consecutive rollback.
    // So, once a rollback has happened, the admin must bump the CCIP version before another rollback.
    require_eq!(
        dest_chain_state.restore_on_action,
        RestoreOnAction::Rollback,
        CcipRouterError::InvalidCcipVersionRollback
    );

    std::mem::swap(
        &mut dest_chain_state.message_number,
        &mut dest_chain_state.message_number_to_restore,
    );

    // restore on next upgrade, as msg nr was of the previously-bumped CCIP version
    dest_chain_state.restore_on_action = RestoreOnAction::Upgrade;

    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn first_upgrade() {
        let state = &mut DestChainState {
            message_number: 5,
            restore_on_action: RestoreOnAction::None, // initial state
            message_number_to_restore: 0,
        };
        upgrade(state).unwrap();
        assert_eq!(
            state,
            &DestChainState {
                message_number: 0,
                restore_on_action: RestoreOnAction::Rollback,
                message_number_to_restore: 5,
            }
        );
    }

    #[test]
    fn second_upgrade() {
        let state = &mut DestChainState {
            message_number: 2,
            restore_on_action: RestoreOnAction::Rollback,
            message_number_to_restore: 5,
        };
        upgrade(state).unwrap();
        assert_eq!(
            state,
            &DestChainState {
                message_number: 0,
                restore_on_action: RestoreOnAction::Rollback,
                message_number_to_restore: 2,
            }
        );
    }

    #[test]
    fn first_rollback() {
        let state = &mut DestChainState {
            message_number: 3,
            restore_on_action: RestoreOnAction::Rollback,
            message_number_to_restore: 2,
        };
        rollback(state).unwrap();
        assert_eq!(
            state,
            &DestChainState {
                message_number: 2,
                restore_on_action: RestoreOnAction::Upgrade,
                message_number_to_restore: 3,
            }
        );
    }

    #[test]
    fn second_rollback() {
        let state = &mut DestChainState {
            message_number: 2,
            restore_on_action: RestoreOnAction::Upgrade,
            message_number_to_restore: 3,
        };
        let result = rollback(state);
        assert!(result.is_err()); // can't rollback twice in a row
    }

    #[test]
    fn upgrade_after_rollback() {
        let state = &mut DestChainState {
            message_number: 2,
            restore_on_action: RestoreOnAction::Upgrade,
            message_number_to_restore: 3,
        };
        upgrade(state).unwrap();
        assert_eq!(
            state,
            &DestChainState {
                message_number: 3,
                restore_on_action: RestoreOnAction::Rollback,
                message_number_to_restore: 2,
            }
        );
    }
}
