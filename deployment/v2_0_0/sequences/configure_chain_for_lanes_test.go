package sequences

import (
	"bytes"
	"testing"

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
