package sequences

import (
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/gagliardetto/solana-go"

	chainsel "github.com/smartcontractkit/chain-selectors"
	tokenapi "github.com/smartcontractkit/chainlink-ccip/deployment/tokens"
	common_utils "github.com/smartcontractkit/chainlink-ccip/deployment/utils"
	datastore_utils "github.com/smartcontractkit/chainlink-ccip/deployment/utils/datastore"
	"github.com/smartcontractkit/chainlink-ccip/deployment/utils/sequences"
	ccvadapters "github.com/smartcontractkit/chainlink-ccip/deployment/v2_0_0/adapters"
	cldf_chain "github.com/smartcontractkit/chainlink-deployments-framework/chain"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	"github.com/smartcontractkit/chainlink-deployments-framework/deployment"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/burnmint_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_router"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/common"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/state"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/tokens"
	"github.com/smartcontractkit/chainlink-ccip-solana/deployment/solcommon"
	routerops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/router"
	tokenpoolops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/tokenpools"
	tokensops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/tokens"
)

// ConfigureTokenForTransfersSequence registers a token admin, sets the pool on the router, and configures
// remote chain configs with rate limits. On Solana, it resolves the token program ID (SPL or SPL2022) from the datastore.
func (a *SolanaAdapter) ConfigureTokenForTransfersSequence() *operations.Sequence[tokenapi.ConfigureTokenForTransfersInput, sequences.OnChainOutput, cldf_chain.BlockChains] {
	return operations.NewSequence(
		"solana-adapter:configure-token-for-transfers",
		solcommon.Version2_0_0,
		"Configure a token for cross-chain transfers across multiple chains",
		func(b operations.Bundle, chains cldf_chain.BlockChains, input tokenapi.ConfigureTokenForTransfersInput) (sequences.OnChainOutput, error) {
			var result sequences.OnChainOutput

			// Resolve the pool version before the first write. The gate below needs the version this call was
			// resolved for: a pool program is shared by every mint and upgraded in place, so its address does
			// not identify an instance version, and taking the datastore's latest ref at that address would
			// set interface_version=2 on a legacy pool. When no version is passed, accept the datastore's only
			// version for this pool type at this address and refuse an ambiguous one — deciding here means an
			// ambiguous input cannot leave the token registered with no lanes configured.
			poolVersion := input.TokenPoolVersion
			if !input.SkipTokenAdminRegistrySetup && poolVersion == nil {
				poolRefs := input.ExistingDataStore.Addresses().Filter(
					datastore.AddressRefByChainSelector(input.ChainSelector),
					datastore.AddressRefByAddress(input.TokenPoolAddress),
					datastore.AddressRefByType(datastore.ContractType(input.PoolType)),
				)
				versions := make(map[string]*semver.Version, len(poolRefs))
				for _, ref := range poolRefs {
					if ref.Version == nil {
						continue
					}
					versions[ref.Version.String()] = ref.Version
				}
				switch len(versions) {
				case 0:
					return sequences.OnChainOutput{}, fmt.Errorf("no %s pool ref with a version found for address %q on chain %d", input.PoolType, input.TokenPoolAddress, input.ChainSelector)
				case 1:
					for _, version := range versions {
						poolVersion = version
					}
					b.Logger.Infof("no TokenPoolVersion supplied; using the only %s pool version registered for address %s on chain %d: %s", input.PoolType, input.TokenPoolAddress, input.ChainSelector, poolVersion)
				default:
					return sequences.OnChainOutput{}, fmt.Errorf("address %q on chain %d has %d %s pool refs with different versions (%s), so it does not identify the pool instance; set TokenPoolVersion for this token", input.TokenPoolAddress, input.ChainSelector, len(versions), input.PoolType, strings.Join(slices.Sorted(maps.Keys(versions)), ", "))
				}
			}

			chain, ok := chains.SolanaChains()[input.ChainSelector]
			if !ok {
				return sequences.OnChainOutput{}, fmt.Errorf("chain with selector %d not defined", input.ChainSelector)
			}

			b.Logger.Info("SVM Registering token:", input)

			routerAddr, err := a.GetRouterAddress(input.ExistingDataStore, input.ChainSelector)
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to get router address: %w", err)
			}

			// Datastore first, then on-chain: a token that is not registered yet still resolves from
			// its address (v1.6 does the same via getTokenMintAndTokenProgram).
			tokenAddr, err := a.resolveTokenRefWithFallback(b, chains, input.ExistingDataStore, chain.Selector, input.TokenRef)
			if err != nil {
				return sequences.OnChainOutput{}, err
			}
			tokenProgramID, err := solcommon.FetchTokenProgramID(b.GetContext(), chain, solana.MustPublicKeyFromBase58(tokenAddr.Address))
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to get token program for mint %s: %w", tokenAddr.Address, err)
			}
			tpAddr := solana.MustPublicKeyFromBase58(input.TokenPoolAddress)

			// Resolve the per-pool-type operations once. The pool type is an input and is identical for
			// every lane, so an unsupported one must be rejected before any write, not on the first lane.
			upsertOp := tokenpoolops.UpsertRemoteChainConfigBurnMint
			upsertRateLimitsOp := tokenpoolops.UpsertRateLimitsBurnMint
			switch input.PoolType {
			case common_utils.BurnMintTokenPool.String():
			case common_utils.LockReleaseTokenPool.String():
				upsertOp = tokenpoolops.UpsertRemoteChainConfigLockRelease
				upsertRateLimitsOp = tokenpoolops.UpsertRateLimitsLockRelease
			default:
				return sequences.OnChainOutput{}, unsupportedTokenPoolTypeError(input.PoolType)
			}

			// Validate every remote config before the first write: Register, SetPool and
			// init_chain_remote_config below all mutate on-chain state, so a payload that can be
			// rejected must not leave a lane partially configured. Remote pool addresses are normalized
			// here too, for the same reason: a malformed address on a later lane must not be discovered
			// after the earlier lanes were initialized.
			normalizedRemotePools := make(map[uint64][]byte, len(input.RemoteChains))
			for remoteChainSelector, remoteChainConfig := range input.RemoteChains {
				if cfgErr := remoteChainConfig.Validate(); cfgErr != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("remote chain config for chain selector %d is invalid: %w", remoteChainSelector, cfgErr)
				}
				_, outboundOK := remoteChainConfig.GetOutboundRateLimitBuckets().DefaultBucket()
				_, inboundOK := remoteChainConfig.GetInboundRateLimitBuckets().DefaultBucket()
				if outboundOK != inboundOK {
					return sequences.OnChainOutput{}, fmt.Errorf("default outbound and inbound rate limits must both be specified together or both omitted for remote chain %d", remoteChainSelector)
				}
				// Store the remote pool address in the width the OffRamp passes to pools: it
				// trims the 32-byte padded message value back to 20 bytes for EVM remotes.
				remoteAddrLen, lenErr := remoteAddressBytesLength(remoteChainSelector)
				if lenErr != nil {
					return sequences.OnChainOutput{}, lenErr
				}
				remotePool, normErr := solcommon.NormalizeAddressSliceLength(remoteChainConfig.RemotePool, remoteAddrLen)
				if normErr != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("normalize remote pool address for chain %d: %w", remoteChainSelector, normErr)
				}
				normalizedRemotePools[remoteChainSelector] = remotePool
			}

			// if no token admin provided, ccip admin becomes the admin
			var tokenAdmin solana.PublicKey
			if input.ExternalAdmin != "" {
				tokenAdmin = solana.MustPublicKeyFromBase58(input.ExternalAdmin)
			}

			// SkipTokenAdminRegistrySetup suppresses every registry write for this chain: the registration,
			// the admin role handover, SetPool below and the per-mint interface version. An earlier changeset
			// in the same MCMS batch already emitted them, and a duplicate proposeAdministrator reverts at
			// execution, blocking every later op on the chain.
			if !input.SkipTokenAdminRegistrySetup {
				rtarOut, regErr := operations.ExecuteOperation(b, routerops.RegisterTokenAdminRegistry, chain, routerops.TokenAdminRegistryParams{
					Router:            solana.PublicKeyFromBytes(routerAddr),
					TokenMint:         solana.MustPublicKeyFromBase58(tokenAddr.Address),
					Admin:             tokenAdmin,
					ExistingAddresses: input.ExistingDataStore.Addresses().Filter(),
				})
				if regErr != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to register token admin registry: %w", regErr)
				}
				// Only the addresses are merged here: Register's batch op is appended per case below, because
				// the queued case replaces it with a combined register+accept batch.
				result.Addresses = append(result.Addresses, rtarOut.Output.Addresses...)
				pendingSigner := rtarOut.Output.PendingSigner

				tokenMintPDA := solana.MustPublicKeyFromBase58(tokenAddr.Address)
				routerPK := solana.PublicKeyFromBytes(routerAddr)
				timelockSigner, hasTimelock, signerErr := solcommon.FindTimelockSignerPDA(input.ExistingDataStore.Addresses().Filter(), chain.Selector, common_utils.CLLQualifier)
				if signerErr != nil {
					return sequences.OnChainOutput{}, signerErr
				}
				deployerPK := chain.Deployer().PublicKey()

				// If the proposed admin is the timelock or the deployer we can sequence Accept here, but the
				// two operations must be ordered carefully: MCMS batch ops do not execute immediately, so an
				// Accept that reads live TAR state after a queued Register would see an incomplete snapshot.
				// The switch below covers both the queued (batch) and the already-confirmed cases.
				// Register only produces batch ops when it had to be queued, so the durable output alone
				// tells us whether it is still unexecuted.
				hasMCMSProposal := len(rtarOut.Output.BatchOps) > 0
				isTimelockPendingAdmin := hasTimelock && pendingSigner == timelockSigner
				isDeployerPendingAdmin := pendingSigner == deployerPK
				// A queued registration with the deployer as proposed admin cannot be completed by this
				// proposal: SetPool below requires the caller to be the registry administrator, and the
				// timelock that executes the proposal cannot accept on the deployer's behalf. Refuse
				// rather than emit a proposal that reverts and blocks the chain's MCMS queue.
				if hasMCMSProposal && isDeployerPendingAdmin {
					return sequences.OnChainOutput{}, fmt.Errorf("mint %s registers through MCMS but the proposed admin is the deployer key %s, which the timelock cannot accept on its behalf; use the timelock as the proposed admin", tokenMintPDA, deployerPK)
				}
				switch {
				case !hasMCMSProposal && (isTimelockPendingAdmin || isDeployerPendingAdmin):
					// Register is confirmed on-chain, so Accept can run and read settled state.
					result.BatchOps = append(result.BatchOps, rtarOut.Output.BatchOps...)
					atarOut, acceptErr := operations.ExecuteOperation(b, routerops.AcceptTokenAdminRegistry, chain, routerops.TokenAdminRegistryParams{
						ExistingAddresses: input.ExistingDataStore.Addresses().Filter(),
						TokenMint:         tokenMintPDA,
						Router:            routerPK,
						Admin:             pendingSigner,
					})
					if acceptErr != nil {
						return sequences.OnChainOutput{}, fmt.Errorf("failed to accept token admin registry: %w", acceptErr)
					}
					mergeOnChainOutput(&result, atarOut.Output)

				case hasMCMSProposal && isTimelockPendingAdmin:
					// Register is queued in MCMS and the timelock is the pending admin: bundle Accept into
					// the same batch op so the two land atomically and Accept never reads the pre-Register
					// snapshot. A deployer pending admin is NOT bundled here: the timelock executes the batch
					// and cannot sign as the deployer, so it falls through to the deferral branch.
					atarIxn, buildErr := routerops.BuildAcceptTokenAdminRegistryInstruction(routerPK, tokenMintPDA, pendingSigner)
					if buildErr != nil {
						return sequences.OnChainOutput{}, fmt.Errorf("failed to build accept token admin registry instruction: %w", buildErr)
					}
					acceptOp, batchErr := solcommon.BuildMCMSBatchOperation(chain.Selector, []solana.Instruction{atarIxn}, routerPK.String(), routerops.ContractType.String())
					if batchErr != nil {
						return sequences.OnChainOutput{}, fmt.Errorf("failed to build MCMS batch for token admin accept: %w", batchErr)
					}
					for _, op := range rtarOut.Output.BatchOps {
						op.Transactions = append(op.Transactions, acceptOp.Transactions...)
						result.BatchOps = append(result.BatchOps, op)
					}

				default:
					// Register is queued (or already settled for a third-party admin): keep its batch ops.
					result.BatchOps = append(result.BatchOps, rtarOut.Output.BatchOps...)
					// The proposed admin is a third party: leave the acceptance to them.
					if !pendingSigner.IsZero() {
						b.Logger.Infof("Deferring token admin role acceptance to proposed admin (%s)", pendingSigner.String())
					}
				}
			}

			b.Logger.Info("SVM Setting token pool:", input)

			fqAddr, err := a.GetFQAddress(input.ExistingDataStore, input.ChainSelector)
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to get fee quoter address: %w", err)
			}

			// The lookup table is keyed by this qualifier. The token's datastore ref is normally
			// qualified by its symbol; when it has none, fall back to the mint address, which is what
			// v1.6 keyed the table by, so the ref stays unique instead of colliding on a blank qualifier.
			tokenSymbol := tokenAddr.Qualifier
			if tokenSymbol == "" {
				tokenSymbol = tokenAddr.Address
			}
			// SetPool writes the peer registry, so it is covered by the skip flag too: a reverse
			// propagation must extend this pool's connectivity without rewriting a registry that is
			// already settled. It also requires the caller to be the registry administrator, which a
			// propagation does not satisfy once the admin has been handed over.
			if !input.SkipTokenAdminRegistrySetup {
				spOut, spErr := operations.ExecuteOperation(b, routerops.SetPool, chain, routerops.PoolParams{
					ExistingAddresses: input.ExistingDataStore.Addresses().Filter(),
					Router:            solana.PublicKeyFromBytes(routerAddr),
					FeeQuoter:         solana.PublicKeyFromBytes(fqAddr),
					TokenMint:         solana.MustPublicKeyFromBase58(tokenAddr.Address),
					TokenPool:         tpAddr,
					TokenProgramID:    tokenProgramID,
					TokenPoolType:     input.PoolType,
					TokenSymbol:       tokenSymbol,
				})
				if spErr != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to set token pool: %w", spErr)
				}
				mergeOnChainOutput(&result, spOut.Output)
			}

			// Set interface_version=2 for v2 pools so the offramp uses the v2 CPI path; otherwise the
			// token stays on v1 (legacy release/mint, no remote chain selector). Uses the poolVersion
			// resolved at the top of this sequence.
			// Reverse propagation only adds a remote pool on this chain, so it must not write the
			// registry at all; that includes the per-mint interface version below.
			if !input.SkipTokenAdminRegistrySetup {
				if poolVersion.Compare(solcommon.Version2_0_0) >= 0 {
					// WithoutExtendedLookupTable: 2.0 lanes skip the lookup table's additional entries and rely on the
					// pool's resolver alone, while 1.6 lanes, which only read whether resolution is enabled, keep them.
					// ManualRegistration appends a multisig mint authority to the table, and only 1.6 lanes need it
					// there: on 2.0 the burn/mint resolver returns it, and a table entry would arrive ahead of the
					// accounts the pool resolves and shift them. With no additional entries this is the same as Standard.
					spiOut, spiErr := operations.ExecuteOperation(b, routerops.SetPoolInterfaceImplementation, chain, routerops.SetPoolInterfaceImplParams{
						Router:                      solana.PublicKeyFromBytes(routerAddr),
						TokenMint:                   solana.MustPublicKeyFromBase58(tokenAddr.Address),
						InterfaceVersion:            2,
						ImplementsAccountResolution: uint8(ccip_router.ResolutionType_WithoutExtendedLookupTable),
					})
					if spiErr != nil {
						return sequences.OnChainOutput{}, fmt.Errorf("failed to set pool interface implementation: %w", spiErr)
					}
					mergeOnChainOutput(&result, spiOut.Output)
					// A pool initialized before 2.0 lacks the token accounts 2.0 transfers use.
					if input.PoolType == common_utils.BurnMintTokenPool.String() || input.PoolType == common_utils.LockReleaseTokenPool.String() {
						if err = ensurePoolTokenAccounts(b, chain, input.ExistingDataStore.Addresses().Filter(),
							tpAddr, solana.MustPublicKeyFromBase58(tokenAddr.Address), tokenProgramID); err != nil {
							return sequences.OnChainOutput{}, err
						}
					}
				}
			}

			tokenMint := solana.MustPublicKeyFromBase58(tokenAddr.Address)
			for remoteChainSelector, remoteChainConfig := range input.RemoteChains {
				remotePool := normalizedRemotePools[remoteChainSelector]
				upsertOut, err := operations.ExecuteOperation(b, upsertOp, chain,
					tokenpoolops.RemoteChainConfig{
						TokenPool:          tpAddr,
						TokenMint:          tokenMint,
						TokenProgramID:     tokenProgramID,
						RemoteSelector:     remoteChainSelector,
						RemoteTokenAddress: remoteChainConfig.RemoteToken,
						RemoteDecimals:     remoteChainConfig.RemoteDecimals,
						RemotePoolAddress:  remotePool,
					})
				if err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to upsert remote chain config for token pool: %w", err)
				}
				// Record the chain config before the rate limits: a new lane's SetChainRateLimit needs the
				// ChainConfig account this creates, and the proposal runs batch ops in the order recorded.
				mergeOnChainOutput(&result, upsertOut.Output)

				outboundRL, outboundOk := remoteChainConfig.GetOutboundRateLimitBuckets().DefaultBucket()
				inboundRL, inboundOk := remoteChainConfig.GetInboundRateLimitBuckets().DefaultBucket()
				switch {
				case outboundOk && inboundOk:
					localDecimals, err := solcommon.GetTokenDecimals(chain, tokenMint)
					if err != nil {
						return sequences.OnChainOutput{}, fmt.Errorf("failed to get token decimals for token on chain with selector %d: %w", chain.Selector, err)
					}
					obRL, ibRL := tokenapi.GenerateTPRLConfigs(
						outboundRL.RateLimit,
						inboundRL.RateLimit,
						localDecimals,
						remoteChainConfig.RemoteDecimals,
						chain.Family(),
						solcommon.Version2_0_0,
						input.PoolType,
					)
					rateLimitOut, err := operations.ExecuteOperation(b, upsertRateLimitsOp, chain,
						tokenpoolops.RemoteChainConfig{
							TokenPool:                 tpAddr,
							TokenMint:                 tokenMint,
							TokenProgramID:            tokenProgramID,
							RemoteSelector:            remoteChainSelector,
							InboundRateLimiterConfig:  ibRL,
							OutboundRateLimiterConfig: obRL,
						})
					if err != nil {
						return sequences.OnChainOutput{}, fmt.Errorf("failed to set rate limits for token pool: %w", err)
					}
					mergeOnChainOutput(&result, rateLimitOut.Output)
				case !outboundOk && !inboundOk:
					// Fast-finality buckets are written by SetTokenPoolRateLimits, not here, so an
					// FF-only config leaves nothing for this sequence to write.
					if _, hasFastFinality := remoteChainConfig.GetOutboundRateLimitBuckets().FastFinalityBucket(); hasFastFinality {
						b.Logger.Warnf("ConfigureTokenForTransfers: skipping rate limit upsert for remote chain %d since no default bucket was provided, and fast-finality rate limits are not written here", remoteChainSelector)
					} else {
						b.Logger.Warnf("ConfigureTokenForTransfers: skipping rate limit upsert for remote chain %d since no default bucket was provided", remoteChainSelector)
					}
				default:
					// Unreachable: the pairing is validated before any write.
					return sequences.OnChainOutput{}, fmt.Errorf("default outbound and inbound rate limits must both be specified together or both omitted for remote chain %d", remoteChainSelector)
				}
			}
			return result, nil
		})
}

// AddressRefToBytes converts an AddressRef to a 32-byte Solana public key.
func (a *SolanaAdapter) AddressRefToBytes(ref datastore.AddressRef) ([]byte, error) {
	return solcommon.ToByteArray(ref)
}

func (a *SolanaAdapter) DeriveTokenAddress(e deployment.Environment, chainSelector uint64, poolRef datastore.AddressRef) (string, error) {
	// A pool config PDA (from ResolveTokenPoolRef's label or the Address field) holds the mint on-chain.
	if chain, ok := e.BlockChains.SolanaChains()[chainSelector]; ok {
		mint, found, err := a.derivePoolMintFromPDA(e.GetContext(), chain, poolRef)
		if err != nil {
			return "", err
		}
		if found {
			return mint.String(), nil
		}
	}
	// Otherwise the token (SPL mint) and pool share the same qualifier (symbol).
	// Look up the token by its qualifier in the datastore.
	return deriveTokenAddressFromQualifier(e.DataStore, chainSelector, poolRef.Qualifier)
}

// deriveTokenAddressFromQualifier returns the mint registered under qualifier, as an SPL Token or a
// Token-2022 mint. A qualifier registered under both token types at different addresses is ambiguous.
func deriveTokenAddressFromQualifier(ds datastore.DataStore, chainSelector uint64, qualifier string) (string, error) {
	var found []datastore.AddressRef
	for _, tokenType := range []deployment.ContractType{solcommon.SPLTokens, solcommon.SPL2022Tokens} {
		ref, err := solcommon.FindLatestRef(ds, datastore.AddressRef{
			Type:      datastore.ContractType(tokenType),
			Qualifier: qualifier,
		}, chainSelector)
		switch {
		case errors.Is(err, solcommon.ErrAddressRefNotFound):
			continue
		case err != nil:
			return "", fmt.Errorf("failed to find %s token for pool qualifier %q on chain %d: %w", tokenType, qualifier, chainSelector, err)
		}
		found = append(found, ref)
	}
	switch {
	case len(found) == 0:
		return "", fmt.Errorf("failed to find token address for pool qualifier %q on chain %d: %w: no %s or %s ref",
			qualifier, chainSelector, solcommon.ErrAddressRefNotFound, solcommon.SPLTokens, solcommon.SPL2022Tokens)
	case len(found) == 2 && found[0].Address != found[1].Address:
		return "", fmt.Errorf("ambiguous token for pool qualifier %q on chain %d: %s %s and %s %s",
			qualifier, chainSelector, found[0].Type, found[0].Address, found[1].Type, found[1].Address)
	}
	return found[0].Address, nil
}

// DeriveTokenDecimals reads the decimals from the on-chain SPL token mint account.
func (a *SolanaAdapter) DeriveTokenDecimals(e deployment.Environment, chainSelector uint64, poolRef datastore.AddressRef, token []byte) (uint8, error) {
	chain, ok := e.BlockChains.SolanaChains()[chainSelector]
	if !ok {
		return 0, fmt.Errorf("chain with selector %d not defined", chainSelector)
	}
	return solcommon.GetTokenDecimals(chain, solana.PublicKeyFromBytes(token))
}

// DeriveTokenPoolCounterpart derives the token pool config PDA using the token mint and pool program as seeds.
func (a *SolanaAdapter) DeriveTokenPoolCounterpart(e deployment.Environment, chainSelector uint64, tokenPool []byte, token []byte) ([]byte, error) {
	decodedTokenPool := solana.PublicKeyFromBytes(tokenPool)
	decodedToken := solana.PublicKeyFromBytes(token)
	// For Solana, the token pool counterpart is derived using the token mint address and the token pool address as seeds.
	pool, err := tokens.TokenPoolConfigAddress(decodedToken, decodedTokenPool)
	if err != nil {
		return nil, fmt.Errorf("failed to derive token pool counterpart: %w", err)
	}
	return pool.Bytes(), nil
}

// IsPoolExternallyOwned implements tokenapi.TokenPoolOwnershipChecker. A Solana pool program is
// shared across mints, so the owner is read from the pool's on-chain state for this token's mint.
// Returns true when neither the MCMS timelock nor the chain deployer owns the pool.
func (a *SolanaAdapter) IsPoolExternallyOwned(e deployment.Environment, chainSelector uint64, poolRef datastore.AddressRef, tokenRef datastore.AddressRef) (bool, error) {
	chain, ok := e.BlockChains.SolanaChains()[chainSelector]
	if !ok {
		return false, fmt.Errorf("solana chain with selector %d not defined", chainSelector)
	}
	// Datastore first, then on-chain: the token may not be registered yet, and an error from this
	// check is fatal to the caller (see D11 for the same fallback in ConfigureTokenForTransfers).
	fullTokenRef, err := a.resolveTokenRefWithFallback(e.OperationsBundle, e.BlockChains, e.DataStore, chainSelector, tokenRef)
	if err != nil {
		return false, fmt.Errorf("failed to resolve token mint for ref (%s): %w", datastore_utils.SprintRef(tokenRef), err)
	}
	fullPoolRef, err := solcommon.FindAndFormatCompatiblePoolRef(e.DataStore, poolRef, chainSelector, datastore_utils.FullRef)
	if err != nil {
		return false, fmt.Errorf("failed to resolve pool ref (%s): %w", datastore_utils.SprintRef(poolRef), err)
	}
	tokenMint, err := solana.PublicKeyFromBase58(fullTokenRef.Address)
	if err != nil {
		return false, fmt.Errorf("invalid token mint address for chain %d: %s: %w", chainSelector, fullTokenRef.Address, err)
	}
	tokenPool, err := solana.PublicKeyFromBase58(fullPoolRef.Address)
	if err != nil {
		return false, fmt.Errorf("invalid token pool address for chain %d: %s: %w", chainSelector, fullPoolRef.Address, err)
	}

	getAuthority := tokenpoolops.GetAuthorityBurnMint
	switch fullPoolRef.Type.String() {
	case common_utils.BurnMintTokenPool.String():
		// Already set to burn mint
	case common_utils.LockReleaseTokenPool.String():
		getAuthority = tokenpoolops.GetAuthorityLockRelease
	case common_utils.CCTPTokenPool.String():
		getAuthority = tokenpoolops.GetAuthorityCctp
	case tokenpoolops.LombardTokenPool.String():
		getAuthority = tokenpoolops.GetAuthorityLombard
	default:
		return false, unsupportedTokenPoolTypeError(fullPoolRef.Type.String())
	}

	timelockSigner, hasTimelock, err := solcommon.FindTimelockSignerPDA(e.DataStore.Addresses().Filter(), chainSelector, common_utils.CLLQualifier)
	if err != nil {
		return false, err
	}
	// The per-mint pool state only exists once the pool is initialized, and skipIfMissingPermissions runs
	// before deploy/init, so an absent state is expected rather than an error: the program's upgrade
	// authority owns the pool until initialization sets the owner.
	poolConfigPDA, err := tokens.TokenPoolConfigAddress(tokenMint, tokenPool)
	if err != nil {
		return false, fmt.Errorf("failed to derive token pool config address for mint %s on chain %d: %w", tokenMint, chainSelector, err)
	}
	initialized, err := common.IsAccountInitialized(e.GetContext(), chain.Client, poolConfigPDA, tokenPool, cldf_solana.SolDefaultCommitment, burnmint_token_pool.Account_State)
	if err != nil {
		return false, fmt.Errorf("failed to read token pool state of %s for mint %s on chain %d: %w", tokenPool, tokenMint, chainSelector, err)
	}
	var owner solana.PublicKey
	if initialized {
		owner, err = getAuthority(e.GetContext(), chain, tokenPool, tokenMint)
		if err != nil {
			return false, fmt.Errorf("failed to get owner of token pool %s for mint %s on chain %d: %w", tokenPool, tokenMint, chainSelector, err)
		}
	} else {
		owner, err = solcommon.GetUpgradeAuthority(chain.Client, tokenPool)
		if err != nil {
			return false, fmt.Errorf("failed to get upgrade authority of uninitialized token pool program %s on chain %d: %w", tokenPool, chainSelector, err)
		}
	}
	externallyOwned := !owner.Equals(chain.Deployer().PublicKey())
	if hasTimelock && owner.Equals(timelockSigner) {
		externallyOwned = false
	}
	return externallyOwned, nil
}

// ManualRegistration in Solana registers a token admin registry for a given token and initializes the token pool in CLL Token Pool Program.
// This sequence is used when the owner of the token pool doesn't have the mint authority over the token, but they want to self serve.
// So, this sequence includes the minimum configuration that CCIP Admin needs to do in the Token Admin Registry and in the Token Pool Program
func (a *SolanaAdapter) ManualRegistration() *operations.Sequence[tokenapi.ManualRegistrationSequenceInput, sequences.OnChainOutput, cldf_chain.BlockChains] {
	return operations.NewSequence(
		"svm-adapter:manual-registration",
		solcommon.Version2_0_0,
		"Manually register a token and token pool on Solana Chain",
		func(b operations.Bundle, chains cldf_chain.BlockChains, input tokenapi.ManualRegistrationSequenceInput) (sequences.OnChainOutput, error) {
			var result sequences.OnChainOutput
			chain, ok := chains.SolanaChains()[input.ChainSelector]
			if !ok {
				return sequences.OnChainOutput{}, fmt.Errorf("chain with selector %d not defined", input.ChainSelector)
			}
			proposedOwner, err := validateManualRegistrationInput(input)
			if err != nil {
				return sequences.OnChainOutput{}, err
			}
			needTokenMultisig := input.SVMExtraArgs != nil && len(input.SVMExtraArgs.CustomerMintAuthorities) > 0
			transferMintAuthority := input.SVMExtraArgs != nil && input.SVMExtraArgs.TransferMintAuthority
			skipPoolInit := input.SVMExtraArgs != nil && input.SVMExtraArgs.SkipTokenPoolInit

			// Resolve the token from the datastore first to avoid RPC calls. A customer-deployed
			// token may not be there yet, so fall back to reading it from chain when the ref
			// carries an address.
			var tokenMint, tokenProgram solana.PublicKey
			tokenSymbol := input.TokenRef.Qualifier
			if tokRef, tokProgram, dsErr := solcommon.GetTokenMintAndTokenProgram(input.ExistingDataStore, input.TokenRef, chain); dsErr == nil {
				if tokenMint, err = solana.PublicKeyFromBase58(tokRef.Address); err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to parse token mint %q: %w", tokRef.Address, err)
				}
				tokenProgram = tokProgram
				tokenSymbol = tokRef.Qualifier
			} else {
				b.Logger.Warnf("Token not found in datastore for ref (%s): %v. Falling back to on-chain lookup.", datastore_utils.SprintRef(input.TokenRef), dsErr)
				if input.TokenRef.Address == "" {
					return sequences.OnChainOutput{}, errors.New("token could not be resolved from the datastore and the token ref has no address for an on-chain lookup")
				}
				if tokenMint, err = solana.PublicKeyFromBase58(input.TokenRef.Address); err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to parse token mint %q: %w", input.TokenRef.Address, err)
				}
				if tokenProgram, err = solcommon.FetchTokenProgramID(b.GetContext(), chain, tokenMint); err != nil {
					return sequences.OnChainOutput{}, err
				}
				// The symbol is only needed to label the multisig and the new token ref.
				if needTokenMultisig && tokenSymbol == "" {
					meta, _, metaErr := tokens.GetTokenMetadata(b.GetContext(), chain.Client, tokenMint)
					if metaErr != nil {
						return sequences.OnChainOutput{}, fmt.Errorf("failed to get token metadata for mint %s: %w", tokenMint, metaErr)
					}
					tokenSymbol = meta.Data.Symbol
				}
			}

			// The pool is needed for initialization, the multisig and the mint authority transfer.
			var tokenPoolRef datastore.AddressRef
			var tokenPool solana.PublicKey
			if !skipPoolInit || needTokenMultisig {
				if tokenPoolRef, err = solcommon.FindAndFormatCompatiblePoolRef(input.ExistingDataStore, input.TokenPoolRef, chain.Selector, datastore_utils.FullRef); err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to find token pool address using the specified reference (%+v): %w", input.TokenPoolRef, err)
				}
				if tokenPool, err = solana.PublicKeyFromBase58(tokenPoolRef.Address); err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to parse token pool address %q: %w", tokenPoolRef.Address, err)
				}
			}

			// Check a requested mint authority transfer before any write, so an invalid request
			// fails without leaving a partial registration behind.
			if transferMintAuthority {
				var alreadyTransferred bool
				if alreadyTransferred, err = checkMintAuthorityTransfer(chain, tokenPoolRef, tokenPool, tokenMint, input.ExistingDataStore.Addresses().Filter()); err != nil {
					return sequences.OnChainOutput{}, err
				}
				if alreadyTransferred {
					b.Logger.Infof("Mint authority of %s is already held by its token multisig, skipping the transfer", tokenMint)
					transferMintAuthority = false
				}
			}

			routerAddr, err := a.GetRouterAddress(input.ExistingDataStore, chain.Selector)
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to get router address: %w", err)
			}
			router := solana.PublicKeyFromBytes(routerAddr)

			////////////////////////////
			/// Token Admin Registry ///
			////////////////////////////

			// An empty proposed owner makes the CCIP admin the token admin.
			rtarOut, err := operations.ExecuteOperation(b, routerops.RegisterTokenAdminRegistry, chain, routerops.TokenAdminRegistryParams{
				Router:            router,
				TokenMint:         tokenMint,
				Admin:             proposedOwner,
				ExistingAddresses: input.ExistingDataStore.Addresses().Filter(),
			})
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to register token admin registry: %w", err)
			}
			mergeOnChainOutput(&result, rtarOut.Output.OnChainOutput)

			/////////////////////////////
			/// Initialize Token Pool ///
			/////////////////////////////

			if !skipPoolInit {
				initTPOp := tokenpoolops.InitializeBurnMint
				transferOwnershipTPOp := tokenpoolops.TransferOwnershipBurnMint
				switch tokenPoolRef.Type.String() {
				case common_utils.BurnMintTokenPool.String():
					// Already set to burn mint
				case common_utils.LockReleaseTokenPool.String():
					initTPOp = tokenpoolops.InitializeLockRelease
					transferOwnershipTPOp = tokenpoolops.TransferOwnershipLockRelease
				default:
					return sequences.OnChainOutput{}, unsupportedTokenPoolTypeError(tokenPoolRef.Type.String())
				}
				rmnRemoteAddr, err := a.GetRMNRemoteAddress(input.ExistingDataStore, chain.Selector)
				if err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to get RMN remote address: %w", err)
				}

				initTPOut, err := operations.ExecuteOperation(b, initTPOp, chain, tokenpoolops.Params{
					TokenPool:      tokenPool,
					TokenMint:      tokenMint,
					TokenProgramID: tokenProgram,
					Router:         router,
					RMNRemote:      solana.PublicKeyFromBytes(rmnRemoteAddr),
				})
				if err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to initialize token pool: %w", err)
				}
				mergeOnChainOutput(&result, initTPOut.Output.OnChainOutput)

				transferOwnershipOut, err := operations.ExecuteOperation(b, transferOwnershipTPOp, chain, tokenpoolops.TokenPoolTransferOwnershipInput{
					Program:   tokenPool,
					NewOwner:  proposedOwner,
					TokenMint: tokenMint,
				})
				if err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to transfer ownership: %w", err)
				}
				mergeOnChainOutput(&result, transferOwnershipOut.Output)
			}

			/////////////////////////////
			/// Create Token Multisig ///
			/////////////////////////////

			if needTokenMultisig {
				// The multisig will be used as the mint authority (or owner) depending on the pool flow.
				// We include the TokenPoolSigner PDA as one of the multisig signers so the Token Pool Program
				// can "sign" via PDA seeds when it needs to act (PDA signing).
				poolSigner, err := tokens.TokenPoolSignerAddress(tokenMint, tokenPool)
				if err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to derive token pool signer address: %w", err)
				}
				createTokenMultisigOutput, err := operations.ExecuteOperation(b, tokensops.CreateTokenMultisig, chain, tokensops.TokenMultisigParams{
					TokenProgram:      tokenProgram,
					Signers:           multisigSigners(poolSigner, input.SVMExtraArgs.CustomerMintAuthorities),
					TokenMint:         tokenMint,
					TokenSymbol:       tokenSymbol,
					ExistingAddresses: input.ExistingDataStore.Addresses().Filter(),
				})
				if err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to create token multisig on-chain: %w", err)
				}
				mergeOnChainOutput(&result, createTokenMultisigOutput.Output)
				if len(createTokenMultisigOutput.Output.Addresses) == 0 {
					return sequences.OnChainOutput{}, errors.New("create token multisig did not return a multisig address")
				}
				multisig, err := solana.PublicKeyFromBase58(createTokenMultisigOutput.Output.Addresses[0].Address)
				if err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to parse multisig address: %w", err)
				}

				// The pool reaches the multisig through the token's lookup table.
				if _, err = operations.ExecuteOperation(b, tokensops.ExtendTokenPoolLookupTable, chain, tokensops.ExtendTokenPoolLookupTableParams{
					Router:    router,
					TokenMint: tokenMint,
					Accounts:  []solana.PublicKey{multisig},
				}); err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to extend token pool lookup table with multisig: %w", err)
				}

				if transferMintAuthority {
					transferOut, err := operations.ExecuteOperation(b, tokenpoolops.TransferMintAuthorityBurnMint, chain, tokenpoolops.Params{
						TokenPool:        tokenPool,
						TokenMint:        tokenMint,
						TokenProgramID:   tokenProgram,
						NewMintAuthority: multisig,
					})
					if err != nil {
						return sequences.OnChainOutput{}, fmt.Errorf("failed to transfer mint authority: %w", err)
					}
					mergeOnChainOutput(&result, transferOut.Output)
				}
			}

			// A token resolved from chain is added to the datastore, when we know enough to build
			// its full ref and it is not there already.
			if tokenSymbol != "" {
				tokenRef, err := newSolanaTokenRef(input.ChainSelector, tokenMint, tokenProgram, tokenSymbol)
				if err != nil {
					return sequences.OnChainOutput{}, err
				}
				existing := input.ExistingDataStore.Addresses().Filter(
					datastore.AddressRefByChainSelector(tokenRef.ChainSelector),
					datastore.AddressRefByQualifier(tokenRef.Qualifier),
					datastore.AddressRefByAddress(tokenRef.Address),
					datastore.AddressRefByType(tokenRef.Type),
				)
				if len(existing) == 0 {
					b.Logger.Infof("Adding token ref (%s) to the datastore", datastore_utils.SprintRef(tokenRef))
					result.Addresses = append(result.Addresses, tokenRef)
				}
			}

			return result, nil
		})
}

// validateManualRegistrationInput checks the input before anything is read from chain, and
// returns the proposed owner (zero when unset).
func validateManualRegistrationInput(input tokenapi.ManualRegistrationSequenceInput) (solana.PublicKey, error) {
	var proposedOwner solana.PublicKey
	if input.ProposedOwner != "" {
		owner, err := solana.PublicKeyFromBase58(input.ProposedOwner)
		if err != nil {
			return solana.PublicKey{}, fmt.Errorf("failed to parse proposed owner %q: %w", input.ProposedOwner, err)
		}
		proposedOwner = owner
	}
	args := input.SVMExtraArgs
	if (args == nil || !args.SkipTokenPoolInit) && proposedOwner.IsZero() {
		return solana.PublicKey{}, errors.New("proposed owner is required to initialize the token pool")
	}
	if args != nil {
		// The multisig takes the pool signer (MultisigThreshold times) plus the non-zero customer
		// authorities (see multisigSigners), up to MaxMultisigSigners. Check that before any write.
		nonZero := 0
		for _, authority := range args.CustomerMintAuthorities {
			if !authority.IsZero() {
				nonZero++
			}
		}
		if args.TransferMintAuthority && nonZero == 0 {
			return solana.PublicKey{}, errors.New("transfer mint authority is set to true but no non-zero customer mint authorities are provided")
		}
		if len(args.CustomerMintAuthorities) > 0 && nonZero == 0 {
			return solana.PublicKey{}, errors.New("customer mint authorities must contain at least one non-zero key")
		}
		if nonZero > maxCustomerMintAuthorities {
			return solana.PublicKey{}, fmt.Errorf("too many non-zero customer mint authorities: %d > %d", nonZero, maxCustomerMintAuthorities)
		}
	}
	return proposedOwner, nil
}

// checkMintAuthorityTransfer verifies that the pool can hand the mint authority to a multisig:
// it must be an upgradable BurnMint pool whose signer PDA currently holds the mint authority.
// It reports true when a token multisig recorded for the mint already holds the authority.
func checkMintAuthorityTransfer(chain cldf_solana.Chain, poolRef datastore.AddressRef, pool, mint solana.PublicKey, existing []datastore.AddressRef) (bool, error) {
	if poolRef.Type.String() != common_utils.BurnMintTokenPool.String() {
		return false, fmt.Errorf("transfer mint authority is only supported for BurnMint token pools, but got pool type '%s'", poolRef.Type)
	}
	authority, err := solcommon.GetUpgradeAuthority(chain.Client, pool)
	if err != nil {
		return false, fmt.Errorf("failed to get upgrade authority for token pool: %w", err)
	}
	if authority.IsZero() {
		return false, errors.New("transfer mint authority requires an upgradable BurnMint token pool, but it is immutable (no upgrade authority)")
	}
	poolSigner, err := tokens.TokenPoolSignerAddress(mint, pool)
	if err != nil {
		return false, fmt.Errorf("failed to derive token pool signer address: %w", err)
	}
	current, err := solcommon.GetTokenMintAuthority(chain, mint)
	if err != nil {
		return false, err
	}
	if current != poolSigner {
		for _, ref := range existing {
			if ref.ChainSelector == chain.Selector && ref.Type == datastore.ContractType(tokensops.TokenMultisigType) &&
				ref.Address == current.String() && ref.Labels.Contains(mint.String()) {
				return true, nil
			}
		}
		return false, fmt.Errorf("transfer mint authority requires the token mint authority to be the pool signer PDA %s, but got %s; refusing to create an orphan multisig", poolSigner, current)
	}
	return false, nil
}

// unsupportedTokenPoolTypeError rejects pool types a sequence does not handle. CCTP and Lombard
// pools are supported for pool updates (rate limits, remote pools, router and admins, ownership),
// but are deployed and configured for lanes by their own changesets, so the error points there.
func unsupportedTokenPoolTypeError(poolType string) error {
	switch poolType {
	case common_utils.CCTPTokenPool.String():
		return fmt.Errorf("token pool type '%s' is deployed and configured for lanes by DeployCCTPChains, not by this changeset", poolType)
	case tokenpoolops.LombardTokenPool.String():
		return fmt.Errorf("token pool type '%s' is deployed and configured for lanes by DeployLombardChains, not by this changeset", poolType)
	default:
		return fmt.Errorf("unsupported token pool type '%s' for Solana", poolType)
	}
}

// The BurnMint pool requires the pool signer to appear at least m times in the multisig (so the
// pool can mint on its own) and at most n-m times. The pool signer is listed exactly m times, so
// the customer authorities fill the remaining slots up to the SPL token multisig limit.
const maxCustomerMintAuthorities = tokensops.MaxMultisigSigners - int(tokensops.MultisigThreshold)

// multisigSigners lists the pool signer PDA MultisigThreshold times, then the non-zero customer
// authorities.
func multisigSigners(poolSigner solana.PublicKey, customer []solana.PublicKey) []solana.PublicKey {
	signers := make([]solana.PublicKey, 0, int(tokensops.MultisigThreshold)+len(customer))
	for range tokensops.MultisigThreshold {
		signers = append(signers, poolSigner)
	}
	for _, s := range customer {
		if !s.IsZero() {
			signers = append(signers, s)
		}
	}
	return signers
}

// newSolanaTokenRef builds the datastore ref for a token mint.
func newSolanaTokenRef(chainSelector uint64, mint, tokenProgram solana.PublicKey, symbol string) (datastore.AddressRef, error) {
	tokenType, err := solcommon.GetTokenProgramType(tokenProgram)
	if err != nil {
		return datastore.AddressRef{}, err
	}
	return datastore.AddressRef{
		ChainSelector: chainSelector,
		Qualifier:     symbol,
		Address:       mint.String(),
		Version:       tokensops.Version,
		Labels:        datastore.NewLabelSet(),
		Type:          datastore.ContractType(tokenType),
	}, nil
}

// SetTokenPoolRateLimits configures inbound/outbound rate limits on a Solana token pool.
// It dispatches to the BurnMint, LockRelease, CCTP or Lombard operation based on the pool type.
func (a *SolanaAdapter) SetTokenPoolRateLimits() *operations.Sequence[tokenapi.TPRLRemotes, sequences.OnChainOutput, cldf_chain.BlockChains] {
	return operations.NewSequence(
		"SetTokenPoolRateLimits",
		solcommon.Version2_0_0,
		"Sets rate limits for a token pool on Solana",
		func(b operations.Bundle, chains cldf_chain.BlockChains, input tokenapi.TPRLRemotes) (sequences.OnChainOutput, error) {
			chain := chains.SolanaChains()[input.ChainSelector]

			// This adapter writes only the default bucket; fast-finality (ChainConfigOverride) rate
			// limits are not written yet, so warn rather than drop one silently. Skip the lane when the
			// caller did not provide a default bucket so an existing on-chain limit is not disabled.
			_, hasFastFinality := input.GetBucketForFinality(true)
			rl, ok := input.GetBucketForFinality(false)
			if !ok {
				if hasFastFinality {
					b.Logger.Warnf("skipping rate limiter config for token pool (%s) on chain %d: no default bucket was provided, and fast-finality rate limits are not written by the Solana adapter yet", datastore_utils.SprintRef(input.TokenPoolRef), input.ChainSelector)
				} else {
					b.Logger.Warnf("skipping rate limiter config for token pool (%s) on chain %d since no default bucket was provided", datastore_utils.SprintRef(input.TokenPoolRef), input.ChainSelector)
				}
				return sequences.OnChainOutput{}, nil
			}
			if hasFastFinality {
				b.Logger.Warnf("fast-finality rate limits are not written by the Solana adapter yet (pool %s, chain %d); the bucket is ignored", datastore_utils.SprintRef(input.TokenPoolRef), input.ChainSelector)
			}

			// The CCTP operation takes its own input type, so it is run separately below.
			op := tokenpoolops.UpsertRateLimitsBurnMint
			isCctp := false
			switch input.TokenPoolRef.Type.String() {
			case common_utils.BurnMintTokenPool.String():
			case common_utils.LockReleaseTokenPool.String():
				op = tokenpoolops.UpsertRateLimitsLockRelease
			case tokenpoolops.LombardTokenPool.String():
				op = tokenpoolops.UpsertRateLimitsLombard
			case common_utils.CCTPTokenPool.String():
				isCctp = true
			default:
				return sequences.OnChainOutput{}, unsupportedTokenPoolTypeError(input.TokenPoolRef.Type.String())
			}
			tokenAddr, tokenProgramID, err := solcommon.GetTokenMintAndTokenProgram(input.ExistingDataStore, input.TokenRef, chain)
			if err != nil {
				return sequences.OnChainOutput{}, err
			}

			tokenMint := solana.MustPublicKeyFromBase58(tokenAddr.Address)
			tokenPool := solana.MustPublicKeyFromBase58(input.TokenPoolRef.Address)
			cfg := tokenpoolops.RemoteChainConfig{
				TokenPool:                 tokenPool,
				TokenMint:                 tokenMint,
				TokenProgramID:            tokenProgramID,
				RemoteSelector:            input.RemoteChainSelector,
				InboundRateLimiterConfig:  rl.InboundRateLimiterConfig,
				OutboundRateLimiterConfig: rl.OutboundRateLimiterConfig,
			}
			var rateLimitOut sequences.OnChainOutput
			if isCctp {
				report, err := operations.ExecuteOperation(b, tokenpoolops.UpsertRateLimitsCctp, chain, tokenpoolops.CctpRemoteChainConfig{RemoteChainConfig: cfg})
				if err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to set rate limits for token pool: %w", err)
				}
				rateLimitOut = report.Output
			} else {
				report, err := operations.ExecuteOperation(b, op, chain, cfg)
				if err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to set rate limits for token pool: %w", err)
				}
				rateLimitOut = report.Output
			}
			return sequences.OnChainOutput{
				BatchOps: rateLimitOut.BatchOps,
			}, nil
		},
	)
}

// DeployToken creates an SPL (or SPL2022) token mint, associated token accounts, and optionally uploads on-chain metadata.
func (a *SolanaAdapter) DeployToken() *operations.Sequence[tokenapi.DeployTokenInput, sequences.OnChainOutput, cldf_chain.BlockChains] {
	return operations.NewSequence(
		"DeployToken",
		solcommon.Version2_0_0,
		"Deploys a token contract on Solana",
		func(b operations.Bundle, chains cldf_chain.BlockChains, input tokenapi.DeployTokenInput) (sequences.OnChainOutput, error) {
			var result sequences.OnChainOutput
			b.Logger.Info("SVM Deploying token:", input)
			chain := chains.SolanaChains()[input.ChainSelector]
			needsTokenDeploy := true
			var rawTokenAddr string

			tokenAddr, err := solcommon.FindLatestRef(input.ExistingDataStore, datastore.AddressRef{
				Type:      datastore.ContractType(input.Type),
				Qualifier: input.Symbol,
			}, chain.Selector)
			if err == nil {
				b.Logger.Info("Token already deployed at address:", tokenAddr.Address)
				needsTokenDeploy = false
				rawTokenAddr = tokenAddr.Address
				// Return the existing ref so callers (e.g. token expansion) get the token ref on a
				// re-run, making the sequence idempotent. Same as the EVM adapter's behavior.
				result.Addresses = append(result.Addresses, tokenAddr)
			}
			if needsTokenDeploy {
				var privateKey solana.PrivateKey
				if input.TokenPrivKey != "" {
					privateKey = solana.MustPrivateKeyFromBase58(input.TokenPrivKey)
				}
				ataList := make([]solana.PublicKey, 0, len(input.Senders))
				for _, sender := range input.Senders {
					ataList = append(ataList, solana.MustPublicKeyFromBase58(sender))
				}
				// PreMint is a human-unit amount, so it is scaled by the token's decimals (as v1.6 and
				// the EVM adapter do). nil means no premint.
				var premint uint64
				if input.PreMint != nil {
					value := tokenapi.ScaleTokenAmount(new(big.Int).SetUint64(*input.PreMint), input.Decimals)
					if !value.IsUint64() {
						return sequences.OnChainOutput{}, fmt.Errorf("pre-mint amount is too large after scaling by decimals: %s", value.String())
					}
					premint = value.Uint64()
				}
				deployOut, err1 := operations.ExecuteOperation(b, tokensops.DeploySolanaToken, chain, tokensops.Params{
					ExistingAddresses:      input.ExistingDataStore.Addresses().Filter(),
					TokenProgramName:       input.Type,
					TokenPrivKey:           privateKey,
					TokenSymbol:            input.Symbol,
					ATAList:                ataList,
					PreMint:                premint,
					DisableFreezeAuthority: input.DisableFreezeAuthority,
					TokenDecimals:          input.Decimals,
				})
				if err1 != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to deploy token: %w", err1)
				}
				result.Addresses = append(result.Addresses, deployOut.Output)
				rawTokenAddr = deployOut.Output.Address
			}
			// irrespective of whether the token was just deployed or already existed, we attempt to upload metadata if it was provided, since the metadata might not have been uploaded in a previous deployment
			if input.TokenMetadata != nil {
				input.TokenMetadata.TokenPubkey = rawTokenAddr
				_, err = operations.ExecuteOperation(b, tokensops.UpsertTokenMetadata, chain, tokensops.TokenMetadataInput{
					ExistingAddresses: input.ExistingDataStore.Addresses().Filter(),
					Metadata:          *input.TokenMetadata,
				})
				if err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to upload token metadata: %w", err)
				}
			}
			return result, nil
		},
	)
}

// DeployTokenVerify is a no-op for Solana; token deployment is verified implicitly by subsequent operations.
func (a *SolanaAdapter) DeployTokenVerify(e deployment.Environment, in tokenapi.DeployTokenInput) error {
	return nil
}

// DeployTokenPoolForToken initializes a token pool account (not a new program), creates the pool signer PDA's ATA,
// and transfers mint authority to the pool signer for BurnMint pools.
func (a *SolanaAdapter) DeployTokenPoolForToken() *operations.Sequence[tokenapi.DeployTokenPoolInput, sequences.OnChainOutput, cldf_chain.BlockChains] {
	return operations.NewSequence(
		"DeployTokenPoolForToken",
		solcommon.Version2_0_0,
		"Configures a token pool for a given token on Solana. Doesn't actually deploy a new token pool contract, as Solana token pools are just accounts.",
		func(b operations.Bundle, chains cldf_chain.BlockChains, input tokenapi.DeployTokenPoolInput) (sequences.OnChainOutput, error) {
			var result sequences.OnChainOutput
			b.Logger.Info("SVM Deploying token pool:", input)
			chain := chains.SolanaChains()[input.ChainSelector]

			op := tokenpoolops.InitializeBurnMint
			updateRLOp := tokenpoolops.UpdateRateLimitAdminBurnMint
			switch input.PoolType {
			case common_utils.BurnMintTokenPool.String():
			case common_utils.LockReleaseTokenPool.String():
				op = tokenpoolops.InitializeLockRelease
				updateRLOp = tokenpoolops.UpdateRateLimitAdminLockRelease
			default:
				return sequences.OnChainOutput{}, unsupportedTokenPoolTypeError(input.PoolType)
			}
			tokenAddr, tokenProgramID, err := solcommon.GetTokenMintAndTokenProgram(input.ExistingDataStore, *input.TokenRef, chain)
			if err != nil {
				return sequences.OnChainOutput{}, err
			}

			// On Solana, token pool programs are pre-deployed and loaded into the validator
			// (via env.toml) and registered in the datastore during PostDeployContractsForSelector
			// with the "program" qualifier. Look up the program address by pool type + version.
			poolProgramRef, err := solcommon.FindAndFormatCompatibleRef(input.ExistingDataStore, datastore.AddressRef{
				ChainSelector: chain.Selector,
				Type:          datastore.ContractType(input.PoolType),
				Version:       input.TokenPoolVersion,
				Qualifier:     solcommon.PoolProgramQualifier,
			}, chain.Selector, datastore_utils.FullRef)
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to find pool program for type %q version %s in datastore: %w", input.PoolType, input.TokenPoolVersion, err)
			}
			tokenPool := solana.MustPublicKeyFromBase58(poolProgramRef.Address)
			routerAddr, err := a.GetRouterAddress(input.ExistingDataStore, input.ChainSelector)
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to get router address: %w", err)
			}
			rmnRemoteAddr, err := a.GetRMNRemoteAddress(input.ExistingDataStore, input.ChainSelector)
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to get RMN remote address: %w", err)
			}

			tokenMint := solana.MustPublicKeyFromBase58(tokenAddr.Address)

			// Resolve the default rate limit admin before the pool is initialized. Both the lookup and the
			// handover below can fail, and a failure after init would leave the pool initialized but unref'd:
			// a retry then sees no fresh pool, skips the handover, and silently keeps the program's initial
			// admin. The lookup only reads the datastore, so it can run up front.
			timelockSigner, hasTimelock, err := solcommon.FindTimelockSignerPDA(input.ExistingDataStore.Addresses().Filter(), chain.Selector, common_utils.CLLQualifier)
			if err != nil {
				return sequences.OnChainOutput{}, err
			}

			// Validate an explicit rate limit admin before the pool is initialized: rejecting it afterwards
			// would leave a deployed pool with no output ref, and a retry — which no longer sees a freshly
			// created pool — would silently keep the program's initial admin.
			var rlAdmin solana.PublicKey
			if input.RateLimitAdmin != "" {
				rlAdmin, err = solana.PublicKeyFromBase58(input.RateLimitAdmin)
				if err != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("rate limit admin address %q is not a valid base58 pubkey: %w", input.RateLimitAdmin, err)
				}
				if rlAdmin.IsZero() {
					return sequences.OnChainOutput{}, errors.New("rate limit admin cannot be the zero pubkey")
				}
			}

			deployOut, err := operations.ExecuteOperation(b, op, chain, tokenpoolops.Params{
				TokenPool:      tokenPool,
				TokenMint:      tokenMint,
				TokenProgramID: tokenProgramID,
				Router:         solana.PublicKeyFromBytes(routerAddr),
				RMNRemote:      solana.PublicKeyFromBytes(rmnRemoteAddr),
			})
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to initialize token pool: %w", err)
			}
			mergeOnChainOutput(&result, deployOut.Output.OnChainOutput)

			// Set the pool's rate limit admin. An explicit input is a deliberate request and is applied on
			// every run. Without one, the timelock becomes the admin only for a freshly created pool or one
			// whose admin is still the deployer, so re-running the same YAML never takes the admin back from
			// whoever holds it now (a Solana pool always has a non-zero admin, and the program rejects a
			// zero key in set_rate_limit_admin, so unlike EVM there is no "reset" semantic here).
			if rlAdmin.IsZero() {
				// No admin was requested: default to the timelock when the pool is ours to hand over. A pool
				// created by this tooling has the deployer as rate limit admin, so that state also covers a
				// retry after a failed handover — which otherwise skips the default and leaves the deployer in
				// place. An operator's own admin never matches the deployer key, so re-runs stay safe.
				switch {
				case !hasTimelock:
					// A chain without MCMS (the devenv) has no timelock, so leave the program's initial admin
					// (the owner) in place.
					b.Logger.Warnf("no timelock signer found for chain %d; leaving the rate limit admin of pool %s unchanged", chain.Selector, tokenPool)
				case !deployOut.Output.Initializer.IsZero():
					rlAdmin = timelockSigner
				default:
					// Not a fresh pool: hand over only if the admin is still the deployer, i.e. the pool was
					// created by this tooling and the handover never completed. An operator's own admin never
					// matches the deployer key, so re-runs stay safe.
					current, curErr := tokenpoolops.GetRateLimitAdmin(b.GetContext(), chain, input.PoolType, tokenPool, tokenMint)
					if curErr != nil {
						// Failing is safe: the pool is already initialized, so nothing is half-applied and the
						// next run retries the handover. Warning instead would return success with the deployer
						// still holding rate limit administration, which is the state this branch exists for.
						return sequences.OnChainOutput{}, fmt.Errorf("failed to read the rate limit admin of pool %s on chain %d: %w", tokenPool, chain.Selector, curErr)
					}
					if current.Equals(chain.Deployer().PublicKey()) {
						rlAdmin = timelockSigner
					}
				}
			}
			if !rlAdmin.IsZero() {
				rlOut, rlErr := operations.ExecuteOperation(b, updateRLOp, chain, tokenpoolops.TokenPoolTransferOwnershipInput{
					Program:   tokenPool,
					TokenMint: tokenMint,
					NewOwner:  rlAdmin,
				})
				if rlErr != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to set rate limit admin: %w", rlErr)
				}
				mergeOnChainOutput(&result, rlOut.Output)
			}

			// Register the pool instance in the output so the framework adds it to the
			// datastore. Downstream steps (ConfigureTokenForTransfers, etc.) look it up by
			// qualifier + type.
			result.Addresses = append(result.Addresses, datastore.AddressRef{
				Address:       tokenPool.String(),
				ChainSelector: chain.Selector,
				Type:          datastore.ContractType(input.PoolType),
				Version:       input.TokenPoolVersion,
				Qualifier:     input.TokenPoolQualifier,
			})

			poolSigner, err := tokens.TokenPoolSignerAddress(tokenMint, tokenPool)
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to derive token pool signer address: %w", err)
			}

			type ATA struct {
				ata          solana.PublicKey
				tokenProgram solana.PublicKey
				mint         solana.PublicKey
				authority    solana.PublicKey
			}
			ataFrom := func(tokenProgram, mint, authority solana.PublicKey) ATA {
				ata, _, aerr := tokens.FindAssociatedTokenAddress(tokenProgram, mint, authority)
				if aerr != nil {
					b.Logger.Warnw("failed to find associated token address", "tokenProgram", tokenProgram.String(), "mint", mint.String(), "authority", authority.String(), "error", aerr)
				}
				return ATA{
					ata:          ata,
					tokenProgram: tokenProgram,
					mint:         mint,
					authority:    authority,
				}
			}

			atas := make([]ATA, 0)
			// ATA for token pool
			atas = append(atas, ataFrom(tokenProgramID, tokenMint, poolSigner))

			linkMint, err := findLinkMint(input.ExistingDataStore.Addresses().Filter(), input.ChainSelector)
			if err != nil {
				return sequences.OnChainOutput{}, err
			}
			fees, err := feeTokens(b.GetContext(), chain, linkMint)
			if err != nil {
				return sequences.OnChainOutput{}, err
			}
			// burn_v2/lock_v2 move the in-token BPS fee into the vault's account for the pool's own
			// mint and fail with MissingFeeVaultTokenAccount once that fee is set, so it is created too.
			if !slices.ContainsFunc(fees, func(ft feeToken) bool { return ft.mint.Equals(tokenMint) }) {
				fees = append(fees, feeToken{mint: tokenMint, program: tokenProgramID})
			}
			for _, ft := range fees {
				vaultPda, _, aerr := state.FindFeeVaultPDA(tokenPool, tokenMint.Bytes())
				if aerr != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to find pool fee vault: %w", aerr)
				}
				atas = append(atas, ataFrom(ft.program, ft.mint, vaultPda))
			}

			for _, ata := range atas {
				ixn, _, ataErr := tokens.CreateAssociatedTokenAccount(
					ata.tokenProgram,
					ata.mint,
					ata.authority,
					chain.Deployer().PublicKey(),
				)
				if ataErr != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to create the instruction to create associated token account for tokenpool (mint: %s, pool: %s, ata/vaultAta: %s): %w", tokenMint.String(), tokenPool.String(), ata.ata.String(), ataErr)
				}
				if confirmErr := chain.Confirm([]solana.Instruction{ixn}); confirmErr != nil {
					return sequences.OnChainOutput{}, fmt.Errorf("failed to create associated token account for tokenpool (mint: %s, pool: %s, ata/vaultATA: %s): %w", tokenMint.String(), tokenPool.String(), ata.ata.String(), confirmErr)
				}
			}

			mintAuthority, err := solcommon.GetTokenMintAuthority(chain, tokenMint)
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to get token mint authority for %s: %w", tokenMint, err)
			}
			// make pool mint_authority for token, if necessary
			if input.PoolType == common_utils.BurnMintTokenPool.String() && tokenMint != solana.WrappedSol {
				if mintAuthority.String() == chain.Deployer().PublicKey().String() {
					ixn, err := tokens.SetTokenMintAuthority(
						tokenProgramID,
						poolSigner,
						tokenMint,
						chain.Deployer().PublicKey(),
					)
					if err != nil {
						return sequences.OnChainOutput{}, fmt.Errorf("failed to generate instructions: %w", err)
					}
					if err := chain.Confirm([]solana.Instruction{ixn}); err != nil {
						return sequences.OnChainOutput{}, fmt.Errorf("failed to set mint authority: %w", err)
					}
					b.Logger.Infow("Setting mint authority", "poolSigner", poolSigner.String())
				} else {
					b.Logger.Warnw("Token's mint authority is not with deployer key, skipping setting poolSigner as mint authority",
						"poolType", input.PoolType, "tokenMint", tokenMint,
						"deployer", chain.Deployer().PublicKey().String(), "poolSigner", poolSigner.String())
				}
			} else {
				b.Logger.Warnw("PoolType is not a BurnMintTokenPool, skipping setting poolSigner as mint authority",
					"poolType", input.PoolType, "tokenMint", tokenMint,
					"deployer", chain.Deployer().PublicKey().String(), "poolSigner", poolSigner.String())
			}

			return result, nil
		},
	)
}

// UpdateAuthorities transfers token pool ownership and rate-limit admin to the timelock signer PDA.
// A CCTP pool also moves its verifier authorities (UpdateCCTPAuthorities).
func (a *SolanaAdapter) UpdateAuthorities() *operations.Sequence[tokenapi.UpdateAuthoritiesInput, sequences.OnChainOutput, *deployment.Environment] {
	return operations.NewSequence(
		"svm-adapter:update-authorities",
		solcommon.Version2_0_0,
		"Update authorities for a token and token pool on Solana Chain",
		func(b operations.Bundle, e *deployment.Environment, input tokenapi.UpdateAuthoritiesInput) (sequences.OnChainOutput, error) {
			var result sequences.OnChainOutput
			chain, ok := e.BlockChains.SolanaChains()[input.ChainSelector]
			if !ok {
				return sequences.OnChainOutput{}, fmt.Errorf("chain with selector %d not defined", input.ChainSelector)
			}
			ds := e.DataStore
			tokenRef, _, err := solcommon.GetTokenMintAndTokenProgram(ds, input.TokenRef, chain)
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to get token and token program address using the specified reference (%+v): %w", input.TokenRef, err)
			}

			timelockSigner, err := solcommon.GetTimelockSignerPDA(
				ds.Addresses().Filter(),
				chain.Selector,
				common_utils.CLLQualifier,
			)
			if err != nil {
				return sequences.OnChainOutput{}, err
			}

			tokenPoolRef, err := solcommon.FindAndFormatCompatiblePoolRef(ds, input.TokenPoolRef, chain.Selector, datastore_utils.FullRef)
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to find token pool address using the specified reference (%+v): %w", input.TokenPoolRef, err)
			}
			tokenMint := solana.MustPublicKeyFromBase58(tokenRef.Address)
			tokenPool := solana.MustPublicKeyFromBase58(tokenPoolRef.Address)

			// Ownership is all this sequence changes: the rate limit admin is set when the pool is
			// deployed (DeployTokenPoolForToken) and is never touched here, matching v1.6. The timelock
			// can still set rate limits as pool owner, so leaving the admin in place costs nothing.
			// CCTP moves the verifier roles too, through the same code as DeployCCTPChains. Its rate limit
			// admin is already the timelock from DeployCCTPChains, so that step skips.
			transferOwnershipTPOp := tokenpoolops.TransferOwnershipBurnMint
			acceptOwnershipTPOp := tokenpoolops.AcceptOwnershipBurnMint
			switch tokenPoolRef.Type.String() {
			case common_utils.BurnMintTokenPool.String():
				// Already set to burn mint
			case common_utils.LockReleaseTokenPool.String():
				transferOwnershipTPOp = tokenpoolops.TransferOwnershipLockRelease
				acceptOwnershipTPOp = tokenpoolops.AcceptOwnershipLockRelease
			case common_utils.CCTPTokenPool.String():
				return UpdateCCTPAuthorities(b, chain, CCTPPoolAuthoritiesInput{Pool: tokenPool, Mint: tokenMint, NewOwner: timelockSigner})
			case tokenpoolops.LombardTokenPool.String():
				transferOwnershipTPOp = tokenpoolops.TransferOwnershipLombard
				acceptOwnershipTPOp = tokenpoolops.AcceptOwnershipLombard
			default:
				return sequences.OnChainOutput{}, unsupportedTokenPoolTypeError(tokenPoolRef.Type.String())
			}

			b.Logger.Infof("Transferring ownership of token pool %s to timelock signer %s", tokenPool.String(), timelockSigner.String())
			transferOwnershipOut, err := operations.ExecuteOperation(b, transferOwnershipTPOp, chain, tokenpoolops.TokenPoolTransferOwnershipInput{
				Program:   tokenPool,
				NewOwner:  timelockSigner,
				TokenMint: tokenMint,
			})
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to transfer ownership: %w", err)
			}
			mergeOnChainOutput(&result, transferOwnershipOut.Output)

			b.Logger.Infof("Accepting ownership of token pool %s by timelock signer %s", tokenPool.String(), timelockSigner.String())
			acceptOwnershipOut, err := operations.ExecuteOperation(b, acceptOwnershipTPOp, chain, tokenpoolops.TokenPoolTransferOwnershipInput{
				Program:   tokenPool,
				NewOwner:  timelockSigner,
				TokenMint: tokenMint,
			})
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("failed to accept ownership: %w", err)
			}
			mergeOnChainOutput(&result, acceptOwnershipOut.Output)

			return result, nil
		})
}

// MigrateLockReleasePoolLiquiditySequence is not yet implemented for Solana.
func (a *SolanaAdapter) MigrateLockReleasePoolLiquiditySequence() *operations.Sequence[tokenapi.MigrateLockReleasePoolLiquidityInput, sequences.OnChainOutput, cldf_chain.BlockChains] {
	return operations.NewSequence(
		"svm-adapter:migrate-lockrelease-pool-liquidity",
		solcommon.Version2_0_0,
		"Migrate lock-release pool liquidity on Solana",
		func(b operations.Bundle, chains cldf_chain.BlockChains, input tokenapi.MigrateLockReleasePoolLiquidityInput) (sequences.OnChainOutput, error) {
			return sequences.OnChainOutput{}, errors.New("MigrateLockReleasePoolLiquiditySequence not yet implemented for Solana")
		},
	)
}

func mergeOnChainOutput(dst *sequences.OnChainOutput, src sequences.OnChainOutput) {
	dst.Addresses = append(dst.Addresses, src.Addresses...)
	dst.BatchOps = append(dst.BatchOps, src.BatchOps...)
}

// remoteAddressBytesLength returns the address width of the remote chain's family, as reported by
// its registered chain family adapter (the same source the lane config's AddressBytesLength uses).
func remoteAddressBytesLength(remoteSelector uint64) (uint8, error) {
	family, err := chainsel.GetSelectorFamily(remoteSelector)
	if err != nil {
		return 0, fmt.Errorf("get chain family for selector %d: %w", remoteSelector, err)
	}
	remoteAdapter, ok := ccvadapters.GetChainFamilyRegistry().GetChainFamily(family)
	if !ok {
		return 0, fmt.Errorf("no chain family adapter registered for %s (selector %d)", family, remoteSelector)
	}
	return remoteAdapter.GetAddressBytesLength(), nil
}
