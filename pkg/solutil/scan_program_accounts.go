package solutil

import (
	"context"
	"fmt"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"
)

// DefaultScanProgramAccountsBatchSize bounds each getMultipleAccounts payload; well
// under maximum of 100 accounts cap.
const DefaultScanProgramAccountsBatchSize = 10

// MultipleAccountsReader is the RPC surface used to read accounts in batches.
type MultipleAccountsReader interface {
	GetMultipleAccountsWithOpts(ctx context.Context, accounts []solana.PublicKey, opts *rpc.GetMultipleAccountsOpts) (*rpc.GetMultipleAccountsResult, error)
}

// ProgramAccountsReader is the RPC surface used to scan program accounts
type ProgramAccountsReader interface {
	MultipleAccountsReader
	GetProgramAccountsWithOpts(ctx context.Context, program solana.PublicKey, opts *rpc.GetProgramAccountsOpts) (rpc.GetProgramAccountsResult, error)
}

// GetMultipleAccountsInBatches reads the accounts with sequential getMultipleAccounts
// calls of at most batchSize keys. The result has one entry for each key, in the same
// order. A missing account is nil. If batchSize <= 0, DefaultScanProgramAccountsBatchSize is used.
func GetMultipleAccountsInBatches(
	ctx context.Context,
	client MultipleAccountsReader,
	keys []solana.PublicKey,
	batchSize int,
) ([]*rpc.Account, error) {
	if batchSize <= 0 {
		batchSize = DefaultScanProgramAccountsBatchSize
	}

	out := make([]*rpc.Account, 0, len(keys))
	for start := 0; start < len(keys); start += batchSize {
		end := min(start+batchSize, len(keys))
		batch := keys[start:end]
		resp, err := client.GetMultipleAccountsWithOpts(ctx, batch, &rpc.GetMultipleAccountsOpts{
			Commitment: rpc.CommitmentConfirmed,
			Encoding:   solana.EncodingBase64,
		})
		if err != nil {
			return nil, fmt.Errorf("get accounts batch [%d:%d]: %w", start, end, err)
		}
		if resp == nil {
			return nil, fmt.Errorf("get accounts batch [%d:%d]: empty response", start, end)
		}
		if len(resp.Value) != len(batch) {
			return nil, fmt.Errorf("get accounts batch [%d:%d]: expected %d, got %d", start, end, len(batch), len(resp.Value))
		}
		out = append(out, resp.Value...)
	}
	return out, nil
}

// ScanProgramAccountsByDiscriminator lists PDAs owned by programID matching the given
// Anchor 8-byte discriminator at offset 0 via getProgramAccounts (pubkeys only), then
// fetches account data via batched getMultipleAccounts. Two-step to stay under RPC
// response-size limits as account count and per-account size grow; sequential batches
// to avoid RPC rate limits. If batchSize <= 0, DefaultScanProgramAccountsBatchSize is used.
func ScanProgramAccountsByDiscriminator(
	ctx context.Context,
	client ProgramAccountsReader,
	programID solana.PublicKey,
	discriminator [8]byte,
	batchSize int,
) ([]rpc.KeyedAccount, error) {
	zero := uint64(0)
	listed, err := client.GetProgramAccountsWithOpts(
		ctx,
		programID,
		&rpc.GetProgramAccountsOpts{
			Commitment: rpc.CommitmentConfirmed,
			Filters: []rpc.RPCFilter{{
				Memcmp: &rpc.RPCFilterMemcmp{Offset: 0, Bytes: discriminator[:]},
			}},
			DataSlice: &rpc.DataSlice{Offset: &zero, Length: &zero},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list program accounts for %s: %w", programID, err)
	}
	if len(listed) == 0 {
		return []rpc.KeyedAccount{}, nil
	}

	pubkeys := make([]solana.PublicKey, len(listed))
	for i, a := range listed {
		pubkeys[i] = a.Pubkey
	}

	accounts, err := GetMultipleAccountsInBatches(ctx, client, pubkeys, batchSize)
	if err != nil {
		return nil, fmt.Errorf("get program accounts for %s: %w", programID, err)
	}
	out := make([]rpc.KeyedAccount, len(pubkeys))
	for i, acct := range accounts {
		out[i] = rpc.KeyedAccount{Pubkey: pubkeys[i], Account: acct}
	}
	return out, nil
}
