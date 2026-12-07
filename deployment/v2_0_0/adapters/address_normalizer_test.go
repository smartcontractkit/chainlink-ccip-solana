package adapters

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	mcms_solana "github.com/smartcontractkit/mcms/sdk/solana"
)

func TestSolanaAddressNormalizer(t *testing.T) {
	n := SolanaAddressNormalizer{}
	pubKey := solana.NewWallet().PublicKey()

	t.Run("base58 round-trips", func(t *testing.T) {
		got, err := n.NormalizeAddress(pubKey.String())
		require.NoError(t, err)
		require.Equal(t, pubKey.String(), got)

		s, err := n.BytesToString(pubKey.Bytes())
		require.NoError(t, err)
		require.Equal(t, pubKey.String(), s)

		b, err := n.StringToBytes(pubKey.String())
		require.NoError(t, err)
		require.Equal(t, pubKey.Bytes(), b)
	})

	t.Run("mcms contract address round-trips", func(t *testing.T) {
		addr := mcms_solana.ContractAddress(pubKey, mcms_solana.PDASeed{1, 2, 3})
		got, err := n.NormalizeAddress(addr)
		require.NoError(t, err)
		require.Equal(t, addr, got)
	})

	t.Run("invalid input errors", func(t *testing.T) {
		_, err := n.NormalizeAddress("not-a-key")
		require.Error(t, err)

		_, err = n.BytesToString([]byte{1, 2, 3})
		require.Error(t, err)

		_, err = n.StringToBytes("not-a-key")
		require.Error(t, err)
	})
}
