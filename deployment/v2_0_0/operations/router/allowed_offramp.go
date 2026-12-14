package router

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"

	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_router"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/state"
)

const (
	// LegacyAllowedOfframpSize is the discriminator-only layout.
	LegacyAllowedOfframpSize = 8
	// AllowedOfframpSize is the discriminator, the selector (offset 8) and the offramp (offset 16).
	AllowedOfframpSize = 8 + 8 + 32

	// Fits well within the transaction size limit.
	upgradeAllowedOfframpsPerTx = 8
)

// AllowedOfframpSeeds are the seeds of an AllowedOfframp PDA.
type AllowedOfframpSeeds struct {
	SourceChainSelector uint64
	OffRamp             solana.PublicKey
}

// ListLegacyAllowedOfframps returns the addresses of the router's discriminator-only AllowedOfframps.
func ListLegacyAllowedOfframps(ctx context.Context, client *rpc.Client, router solana.PublicKey) ([]solana.PublicKey, error) {
	accounts, err := client.GetProgramAccountsWithOpts(ctx, router, &rpc.GetProgramAccountsOpts{
		Commitment: cldf_solana.SolDefaultCommitment,
		DataSlice:  &rpc.DataSlice{Offset: new(uint64), Length: new(uint64)},
		Filters: []rpc.RPCFilter{
			{DataSize: LegacyAllowedOfframpSize},
			{Memcmp: &rpc.RPCFilterMemcmp{Offset: 0, Bytes: ccip_router.Account_AllowedOfframp[:]}},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list legacy AllowedOfframp accounts of router %s: %w", router, err)
	}
	addresses := make([]solana.PublicKey, 0, len(accounts))
	for _, a := range accounts {
		addresses = append(addresses, a.Pubkey)
	}
	return addresses, nil
}

// MatchAllowedOfframps recovers the seeds of legacy AllowedOfframps by deriving every candidate pair.
// It returns the matched seeds and the unmatched accounts, both sorted.
func MatchAllowedOfframps(router solana.PublicKey, legacy []solana.PublicKey, selectors []uint64, offRamps []solana.PublicKey) ([]AllowedOfframpSeeds, []solana.PublicKey, error) {
	pending := make(map[solana.PublicKey]struct{}, len(legacy))
	for _, a := range legacy {
		pending[a] = struct{}{}
	}
	var matched []AllowedOfframpSeeds
	for _, offRamp := range dedupKeys(offRamps) {
		for _, selector := range dedupSelectors(selectors) {
			if len(pending) == 0 {
				break
			}
			pda, err := state.FindAllowedOfframpPDA(selector, offRamp, router)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to derive AllowedOfframp PDA for selector %d and offramp %s: %w", selector, offRamp, err)
			}
			if _, ok := pending[pda]; ok {
				matched = append(matched, AllowedOfframpSeeds{SourceChainSelector: selector, OffRamp: offRamp})
				delete(pending, pda)
			}
		}
	}
	unmatched := make([]solana.PublicKey, 0, len(pending))
	for a := range pending {
		unmatched = append(unmatched, a)
	}
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].SourceChainSelector != matched[j].SourceChainSelector {
			return matched[i].SourceChainSelector < matched[j].SourceChainSelector
		}
		return matched[i].OffRamp.String() < matched[j].OffRamp.String()
	})
	sort.Slice(unmatched, func(i, j int) bool { return unmatched[i].String() < unmatched[j].String() })
	return matched, unmatched, nil
}

// NewUpgradeAllowedOfframpInstruction builds upgrade_allowed_offramp; authority pays the extra rent.
func NewUpgradeAllowedOfframpInstruction(router, authority solana.PublicKey, seeds AllowedOfframpSeeds) (solana.Instruction, error) {
	configPDA, _, err := state.FindConfigPDA(router)
	if err != nil {
		return nil, fmt.Errorf("failed to derive router config PDA: %w", err)
	}
	allowedOfframpPDA, err := state.FindAllowedOfframpPDA(seeds.SourceChainSelector, seeds.OffRamp, router)
	if err != nil {
		return nil, fmt.Errorf("failed to derive allowed offramp PDA: %w", err)
	}
	eventAuthority, _, err := state.FindEventAuthorityPDA(router)
	if err != nil {
		return nil, fmt.Errorf("failed to derive router event authority PDA: %w", err)
	}
	raw, err := ccip_router.NewUpgradeAllowedOfframpInstruction(
		seeds.SourceChainSelector,
		seeds.OffRamp,
		configPDA,
		allowedOfframpPDA,
		authority,
		solana.SystemProgramID,
		eventAuthority,
		router,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to build upgrade allowed offramp instruction: %w", err)
	}
	data, err := raw.Data()
	if err != nil {
		return nil, fmt.Errorf("failed to extract data payload from upgrade allowed offramp instruction: %w", err)
	}
	// The bindings' program ID may be set to another router.
	return solana.NewInstruction(router, raw.Accounts(), data), nil
}

type UpgradeAllowedOfframpsParams struct {
	Router solana.PublicKey
	Seeds  []AllowedOfframpSeeds
}

type UpgradeAllowedOfframpsOutput struct {
	Upgraded []AllowedOfframpSeeds
}

// UpgradeAllowedOfframps upgrades the given legacy AllowedOfframps, skipping missing or upgraded ones.
// The deployer signs directly, even under MCMS, as the instruction is permissionless.
var UpgradeAllowedOfframps = operations.NewOperation(
	"router:upgrade-allowed-offramps",
	Version,
	"Upgrades the Router's AllowedOfframp accounts to the layout that stores their source chain selector and offramp",
	func(b operations.Bundle, chain cldf_solana.Chain, input UpgradeAllowedOfframpsParams) (UpgradeAllowedOfframpsOutput, error) {
		deployer := chain.Deployer().PublicKey()
		var out UpgradeAllowedOfframpsOutput
		var batch []solana.Instruction
		var batchSeeds []AllowedOfframpSeeds
		flush := func() error {
			if len(batch) == 0 {
				return nil
			}
			if err := chain.Confirm(batch); err != nil {
				return fmt.Errorf("failed to upgrade AllowedOfframps %v: %w", batchSeeds, err)
			}
			out.Upgraded = append(out.Upgraded, batchSeeds...)
			batch, batchSeeds = nil, nil
			return nil
		}
		for _, seeds := range input.Seeds {
			legacy, err := isLegacyAllowedOfframp(b.GetContext(), chain.Client, input.Router, seeds)
			if err != nil {
				return out, err
			}
			if !legacy {
				b.Logger.Infow("AllowedOfframp is missing or already upgraded, skipping",
					"router", input.Router, "sourceChainSelector", seeds.SourceChainSelector, "offRamp", seeds.OffRamp)
				continue
			}
			ix, err := NewUpgradeAllowedOfframpInstruction(input.Router, deployer, seeds)
			if err != nil {
				return out, err
			}
			batch = append(batch, ix)
			batchSeeds = append(batchSeeds, seeds)
			if len(batch) == upgradeAllowedOfframpsPerTx {
				if err := flush(); err != nil {
					return out, err
				}
			}
		}
		if err := flush(); err != nil {
			return out, err
		}
		b.Logger.Infow("Upgraded AllowedOfframps", "router", input.Router, "count", len(out.Upgraded))
		return out, nil
	},
)

// upgradeLegacyAllowedOfframp is best-effort: a Router without the instruction rejects it, and a
// legacy account is still a valid allowlist entry.
func upgradeLegacyAllowedOfframp(b operations.Bundle, chain cldf_solana.Chain, router solana.PublicKey, seeds AllowedOfframpSeeds) {
	legacy, err := isLegacyAllowedOfframp(b.GetContext(), chain.Client, router, seeds)
	if err != nil || !legacy {
		if err != nil {
			b.Logger.Warnw("Could not check the AllowedOfframp layout, leaving it as it is", "router", router,
				"sourceChainSelector", seeds.SourceChainSelector, "offRamp", seeds.OffRamp, "error", err)
		}
		return
	}
	ix, err := NewUpgradeAllowedOfframpInstruction(router, chain.Deployer().PublicKey(), seeds)
	if err == nil {
		err = chain.Confirm([]solana.Instruction{ix})
	}
	if err != nil {
		b.Logger.Warnw("Could not upgrade AllowedOfframp to the current layout, continuing with the legacy one", "router", router,
			"sourceChainSelector", seeds.SourceChainSelector, "offRamp", seeds.OffRamp, "error", err)
		return
	}
	b.Logger.Infow("Upgraded AllowedOfframp to the current layout", "router", router,
		"sourceChainSelector", seeds.SourceChainSelector, "offRamp", seeds.OffRamp)
}

// isLegacyAllowedOfframp reports whether the AllowedOfframp exists in the discriminator-only layout.
func isLegacyAllowedOfframp(ctx context.Context, client *rpc.Client, router solana.PublicKey, seeds AllowedOfframpSeeds) (bool, error) {
	pda, err := state.FindAllowedOfframpPDA(seeds.SourceChainSelector, seeds.OffRamp, router)
	if err != nil {
		return false, fmt.Errorf("failed to derive allowed offramp PDA: %w", err)
	}
	info, err := client.GetAccountInfoWithOpts(ctx, pda, &rpc.GetAccountInfoOpts{Commitment: cldf_solana.SolDefaultCommitment})
	if err != nil {
		if errors.Is(err, rpc.ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("failed to read allowed offramp account %s: %w", pda, err)
	}
	if !info.Value.Owner.Equals(router) {
		return false, nil
	}
	return len(info.Value.Data.GetBinary()) == LegacyAllowedOfframpSize, nil
}

func dedupKeys(keys []solana.PublicKey) []solana.PublicKey {
	seen := make(map[solana.PublicKey]struct{}, len(keys))
	out := make([]solana.PublicKey, 0, len(keys))
	for _, k := range keys {
		if _, ok := seen[k]; !ok {
			seen[k] = struct{}{}
			out = append(out, k)
		}
	}
	return out
}

func dedupSelectors(selectors []uint64) []uint64 {
	seen := make(map[uint64]struct{}, len(selectors))
	out := make([]uint64, 0, len(selectors))
	for _, s := range selectors {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}
