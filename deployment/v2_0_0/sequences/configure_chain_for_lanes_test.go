package sequences

import (
	"bytes"
	"testing"

	chainsel "github.com/smartcontractkit/chain-selectors"
	"github.com/stretchr/testify/require"
)

func TestNormalizeSourceOnRamp(t *testing.T) {
	t.Parallel()

	evm := bytes.Repeat([]byte{0x11}, 20)
	stellar := append([]byte{0x00, 0x00, 0x00, 0x12, 0x00, 0x00, 0x00, 0x01}, bytes.Repeat([]byte{0x22}, 32)...)
	tests := []struct {
		name string
		in   []byte
		want []byte
	}{
		{name: "pads EVM address", in: evm, want: append(make([]byte, 12), evm...)},
		{name: "passes Solana address through", in: bytes.Repeat([]byte{0x33}, 32), want: bytes.Repeat([]byte{0x33}, 32)},
		{name: "passes Stellar wire address through", in: stellar, want: stellar},
		{name: "passes maximum length wire address through", in: bytes.Repeat([]byte{0x44}, 64), want: bytes.Repeat([]byte{0x44}, 64)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := normalizeSourceOnRamp(tt.in)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestSourcePoolAddressLength(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		selector           uint64
		addressBytesLength uint8
		want               uint8
	}{
		{name: "preserves EVM width", selector: chainsel.ETHEREUM_TESTNET_SEPOLIA.Selector, addressBytesLength: 20, want: 20},
		{name: "preserves Solana width", selector: chainsel.SOLANA_DEVNET.Selector, addressBytesLength: 32, want: 32},
		{name: "uses raw Stellar source pool width", selector: chainsel.STELLAR_TESTNET.Selector, addressBytesLength: 56, want: 32},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := sourcePoolAddressLength(tt.selector, tt.addressBytesLength)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}

	t.Run("rejects unknown selector", func(t *testing.T) {
		t.Parallel()
		got, err := sourcePoolAddressLength(0, 32)
		require.Error(t, err)
		require.Zero(t, got)
	})
}
