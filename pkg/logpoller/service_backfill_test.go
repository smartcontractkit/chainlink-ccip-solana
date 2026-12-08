package logpoller_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/logger"

	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/logpoller"
)

// pagedRPC is a chain with one signature per slot. It serves signatures newest first, in pages, like getSignaturesForAddress.
// It records each block fetch.
type pagedRPC struct {
	sigs     []*rpc.TransactionSignature
	pageSize int

	mu      sync.Mutex
	fetched []uint64
}

func newPagedRPC(newest uint64, pageSize int) *pagedRPC {
	r := &pagedRPC{pageSize: pageSize}
	for slot := newest; slot >= 1; slot-- {
		var sig solana.Signature
		sig[0], sig[1], sig[2] = byte(slot), byte(slot>>8), byte(slot>>16)
		r.sigs = append(r.sigs, &rpc.TransactionSignature{Slot: slot, Signature: sig})
	}
	return r
}

func (r *pagedRPC) GetSignaturesForAddressWithOpts(_ context.Context, _ solana.PublicKey, opts *rpc.GetSignaturesForAddressOpts) ([]*rpc.TransactionSignature, error) {
	start := 0
	if !opts.Before.IsZero() {
		start = slices.IndexFunc(r.sigs, func(s *rpc.TransactionSignature) bool { return s.Signature == opts.Before }) + 1
	}
	return r.sigs[start:min(start+r.pageSize, len(r.sigs))], nil
}

func (r *pagedRPC) GetBlockWithOpts(_ context.Context, slot uint64, _ *rpc.GetBlockOpts) (*rpc.GetBlockResult, error) {
	r.mu.Lock()
	r.fetched = append(r.fetched, slot)
	r.mu.Unlock()
	height := slot - 1
	blockTime := solana.UnixTimeSeconds(0)
	return &rpc.GetBlockResult{BlockHeight: &height, BlockTime: &blockTime}, nil
}

func (r *pagedRPC) GetFirstAvailableBlock(context.Context) (uint64, error) { return 0, nil }

func (r *pagedRPC) GetSlot(context.Context, rpc.CommitmentType) (uint64, error) {
	return r.sigs[0].Slot, nil
}

func (r *pagedRPC) fetchedSlots() []uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := slices.Clone(r.fetched)
	slices.Sort(out)
	return out
}

// A source reader that is far behind asks for a small window below many pages of newer signatures.
// Only the blocks inside that window may be fetched.
// The window [1000, 1100] is 39 pages below the newest slot (5000).
// Without the upper bound fix, the service fetches every block from 1000 up to the first page.
func TestServiceFetchEventsFetchesOnlyRequestedWindowWhenFarBehind(t *testing.T) {
	const newest, pageSize = 5000, 100
	const fromSlot, toSlot = 1000, 1100

	client := newPagedRPC(newest, pageSize)
	svc, err := logpoller.NewService(client, solana.PublicKey{0x01}, "fetch-window-far-behind", logger.Test(t), logpoller.DefaultConfig())
	require.NoError(t, err)
	require.NoError(t, svc.Start(t.Context()))
	t.Cleanup(func() { require.NoError(t, svc.Close()) })

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err = svc.FetchEvents(ctx, fromSlot, toSlot)
	require.NoError(t, err)

	var want []uint64
	for slot := uint64(fromSlot); slot <= toSlot; slot++ {
		want = append(want, slot)
	}
	require.Equal(t, want, client.fetchedSlots())
}
