package ccip

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"
)

func TestFirstFailingProgram(t *testing.T) {
	t.Parallel()
	offramp := solana.NewWallet().PublicKey()
	receiver := solana.NewWallet().PublicKey()
	pool := solana.NewWallet().PublicKey()

	tests := []struct {
		name string
		logs []string
		want solana.PublicKey
	}{
		{
			// CPI failure: the receiver's failed line logs before the offramp's.
			name: "receiver failure inside execute_v2",
			logs: []string{
				"Program " + offramp.String() + " invoke [1]",
				"Program log: Instruction: ExecuteV2",
				"Program " + receiver.String() + " invoke [2]",
				"Program log: Error Code: AccountNotInitialized. Error Number: 3012.",
				"Program " + receiver.String() + " failed: custom program error: 0xbc4",
				"Program " + offramp.String() + " failed: custom program error: 0xbc4",
			},
			want: receiver,
		},
		{
			name: "offramp failure without CPI",
			logs: []string{
				"Program " + offramp.String() + " invoke [1]",
				"Program " + offramp.String() + " failed: custom program error: 0x1780",
			},
			want: offramp,
		},
		{
			name: "token pool failure before the receiver runs",
			logs: []string{
				"Program " + pool.String() + " invoke [2]",
				"Program " + pool.String() + " failed: custom program error: 0x12",
				"Program " + offramp.String() + " failed: custom program error: 0x12",
			},
			want: pool,
		},
		{name: "no failed line", logs: []string{"Program log: Instruction: ExecuteV2"}},
		{name: "no logs", logs: nil},
		{name: "failed line with an invalid pubkey", logs: []string{"Program not-a-pubkey failed: custom program error: 0x1"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			pk, ok := FirstFailingProgram(test.logs)
			if test.want.IsZero() {
				require.False(t, ok)
				return
			}
			require.True(t, ok)
			require.Equal(t, test.want, pk)
		})
	}
}
