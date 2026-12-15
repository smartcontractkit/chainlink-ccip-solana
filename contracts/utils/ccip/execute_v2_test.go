package ccip

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"
)

func TestFirstFailureAttribution_CallbackScope(t *testing.T) {
	t.Parallel()
	receiver := solana.NewWallet().PublicKey()
	failure := "Program " + receiver.String() + " failed: custom program error: 0xbc4"

	tests := []struct {
		name string
		logs []string
		want bool
	}{
		{name: "v1 callback", logs: []string{"Program log: Instruction: CcipReceive", failure}, want: true},
		{name: "v2 callback", logs: []string{"Program log: Instruction: CcipReceiveV2", failure}, want: true},
		{name: "ccv query", logs: []string{"Program log: Instruction: GetCcvsAndFinalityConfig", failure}},
		{
			name: "v2 callback after successful query",
			logs: []string{
				"Program log: Instruction: ExecuteV2",
				"Program log: Instruction: GetCcvsAndFinalityConfig",
				"Program log: Instruction: CcipReceiveV2",
				failure,
			},
			want: true,
		},
		{
			name: "later execute resets earlier callback",
			logs: []string{
				"Program log: Instruction: CcipReceive",
				"Program log: Instruction: ExecuteV2",
				"Program log: Instruction: GetCcvsAndFinalityConfig",
				failure,
			},
		},
		{name: "no failure", logs: []string{"Program log: Instruction: CcipReceive"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, inCallback, _ := FirstFailureAttribution(test.logs)
			require.Equal(t, test.want, inCallback)
		})
	}
}

func TestFirstFailureAttribution(t *testing.T) {
	t.Parallel()
	offramp := solana.NewWallet().PublicKey()
	receiver := solana.NewWallet().PublicKey()
	pool := solana.NewWallet().PublicKey()
	token := solana.NewWallet().PublicKey()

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
		{
			name: "direct receiver failure with dispatch log",
			logs: []string{
				"Program " + offramp.String() + " invoke [1]",
				"Program log: Instruction: ExecuteV2",
				"Program " + receiver.String() + " invoke [2]",
				"Program log: Instruction: CcipReceive",
				"Program " + receiver.String() + " failed: custom program error: 0xbc4",
			},
			want: receiver,
		},
		{
			// The receiver propagates a token CPI rejection: blame the callback.
			name: "nested cpi failure inside callback",
			logs: []string{
				"Program " + offramp.String() + " invoke [1]",
				"Program log: Instruction: ExecuteV2",
				"Program " + receiver.String() + " invoke [2]",
				"Program log: Instruction: CcipReceive",
				"Program " + token.String() + " invoke [3]",
				"Program " + token.String() + " failed: custom program error: 0x1",
				"Program " + receiver.String() + " failed: custom program error: 0x1",
				"Program " + offramp.String() + " failed: custom program error: 0x1",
			},
			want: receiver,
		},
		{
			name: "deep nested failure inside callback",
			logs: []string{
				"Program " + offramp.String() + " invoke [1]",
				"Program log: Instruction: ExecuteV2",
				"Program " + receiver.String() + " invoke [2]",
				"Program log: Instruction: CcipReceive",
				"Program " + token.String() + " invoke [3]",
				"Program " + pool.String() + " invoke [4]",
				"Program " + pool.String() + " failed: custom program error: 0x1",
			},
			want: receiver,
		},
		{
			name: "callback success then offramp failure",
			logs: []string{
				"Program " + offramp.String() + " invoke [1]",
				"Program log: Instruction: ExecuteV2",
				"Program " + receiver.String() + " invoke [2]",
				"Program log: Instruction: CcipReceive",
				"Program " + receiver.String() + " success",
				"Program " + offramp.String() + " failed: custom program error: 0x1780",
			},
			want: offramp,
		},
		{
			name: "cpi failure after the callback succeeded",
			logs: []string{
				"Program " + offramp.String() + " invoke [1]",
				"Program log: Instruction: ExecuteV2",
				"Program " + receiver.String() + " invoke [2]",
				"Program log: Instruction: CcipReceive",
				"Program " + receiver.String() + " success",
				"Program " + pool.String() + " invoke [2]",
				"Program " + pool.String() + " failed: custom program error: 0x12",
			},
			want: pool,
		},
		{
			name: "nested failure outside the callback stays with the child",
			logs: []string{
				"Program " + offramp.String() + " invoke [1]",
				"Program log: Instruction: ExecuteV2",
				"Program " + receiver.String() + " invoke [2]",
				"Program log: Instruction: GetCcvsAndFinalityConfig",
				"Program " + token.String() + " invoke [3]",
				"Program " + token.String() + " failed: custom program error: 0x1",
			},
			want: token,
		},
		{
			name: "later execute resets the callback scope",
			logs: []string{
				"Program " + offramp.String() + " invoke [1]",
				"Program log: Instruction: ExecuteV2",
				"Program " + receiver.String() + " invoke [2]",
				"Program log: Instruction: CcipReceive",
				"Program " + receiver.String() + " success",
				"Program " + offramp.String() + " success",
				"Program " + offramp.String() + " invoke [1]",
				"Program log: Instruction: ExecuteV2",
				"Program " + receiver.String() + " invoke [2]",
				"Program " + token.String() + " invoke [3]",
				"Program " + token.String() + " failed: custom program error: 0x1",
			},
			want: token,
		},
		{name: "no failed line", logs: []string{"Program log: Instruction: ExecuteV2"}},
		{name: "no logs", logs: nil},
		{name: "failed line with an invalid pubkey", logs: []string{"Program not-a-pubkey failed: custom program error: 0x1"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			pk, _, ok := FirstFailureAttribution(test.logs)
			if test.want.IsZero() {
				require.False(t, ok)
				return
			}
			require.True(t, ok)
			require.Equal(t, test.want, pk)
		})
	}
}
