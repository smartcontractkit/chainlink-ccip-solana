package solcommon

import (
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
)

func TestRefVersionMatches(t *testing.T) {
	v := semver.MustParse
	require.True(t, RefVersionMatches(v("2.0.1"), v("2.0.0")))
	require.True(t, RefVersionMatches(v("2.0.0"), v("2.0.1")))
	require.False(t, RefVersionMatches(v("1.6.0"), v("2.0.0")))
	require.False(t, RefVersionMatches(v("2.0.0"), v("1.6.0")))
	require.True(t, RefVersionMatches(v("1.6.4"), v("1.6.0")), "a 1.x lookup takes any 1.x ref")
	require.False(t, RefVersionMatches(nil, v("2.0.0")))
	require.True(t, RefVersionMatches(v("1.6.0"), nil))
}

func TestAddressRefByMajorVersion(t *testing.T) {
	refs := []datastore.AddressRef{
		{Address: "a", Version: semver.MustParse("1.6.0")},
		{Address: "b", Version: semver.MustParse("2.0.0")},
		{Address: "c", Version: semver.MustParse("2.1.0")},
		{Address: "d"},
	}
	got := AddressRefByMajorVersion(semver.MustParse("2.0.0"))(refs)
	require.Equal(t, []datastore.AddressRef{refs[1], refs[2]}, got)
}

func TestFindCompatibleRef(t *testing.T) {
	const sel = uint64(16423721717087811551)
	typ := datastore.ContractType("Router")
	ref := func(version, address string) datastore.AddressRef {
		return datastore.AddressRef{ChainSelector: sel, Type: typ, Version: semver.MustParse(version), Address: address}
	}
	build := func(refs ...datastore.AddressRef) datastore.DataStore {
		ds := datastore.NewMemoryDataStore()
		for _, r := range refs {
			require.NoError(t, ds.Addresses().Add(r))
		}
		return ds.Seal()
	}
	query := datastore.AddressRef{Type: typ, Version: semver.MustParse("2.0.0")}

	t.Run("a 2.0.1-only datastore resolves a 2.0.0 lookup", func(t *testing.T) {
		got, err := FindCompatibleRef(build(ref("2.0.1", "a")), query, sel)
		require.NoError(t, err)
		require.Equal(t, "2.0.1", got.Version.String())
	})
	t.Run("2.0.0 and 2.0.1 at one address resolve to the highest", func(t *testing.T) {
		got, err := FindCompatibleRef(build(ref("2.0.0", "a"), ref("2.0.1", "a")), query, sel)
		require.NoError(t, err)
		require.Equal(t, "2.0.1", got.Version.String())
	})
	t.Run("1.6.0 never satisfies a 2.x lookup", func(t *testing.T) {
		_, err := FindCompatibleRef(build(ref("1.6.0", "a")), query, sel)
		require.ErrorIs(t, err, ErrAddressRefNotFound)
	})
	t.Run("1.6.0 and 2.0.0 at one address pick the 2.x ref", func(t *testing.T) {
		got, err := FindCompatibleRef(build(ref("1.6.0", "a"), ref("2.0.0", "a")), query, sel)
		require.NoError(t, err)
		require.Equal(t, "2.0.0", got.Version.String())
	})
	t.Run("different addresses at the highest version are ambiguous", func(t *testing.T) {
		other := ref("2.0.1", "b")
		other.Qualifier = "other"
		_, err := FindCompatibleRef(build(ref("2.0.1", "a"), other), query, sel)
		require.ErrorContains(t, err, "ambiguous")
	})
	t.Run("GetDataStoreAddress falls back to the version line", func(t *testing.T) {
		ds := build(datastore.AddressRef{ChainSelector: sel, Type: typ, Version: semver.MustParse("2.0.1"), Address: "11111111111111111111111111111111"})
		_, err := GetDataStoreAddress(ds, datastore.NewAddressRefKey(sel, typ, semver.MustParse("2.0.0"), ""))
		require.NoError(t, err)
	})

	// An address in the query must actually narrow the lookup: two pools of the same type and version
	// at different addresses are otherwise ambiguous.
	t.Run("an address in the query filters by address", func(t *testing.T) {
		a, b := ref("2.0.0", "a"), ref("2.0.0", "b")
		a.Qualifier, b.Qualifier = "qa", "qb"
		ds := build(a, b)

		_, err := FindCompatibleRef(ds, query, sel)
		require.ErrorContains(t, err, "ambiguous", "without an address the two pools cannot be told apart")

		got, err := FindCompatibleRef(ds, datastore.AddressRef{Address: "b"}, sel)
		require.NoError(t, err)
		require.Equal(t, "b", got.Address)
	})

	// A partial ref from a user only carries an address, so an empty type must match any type.
	t.Run("an address-only query resolves and recovers the type", func(t *testing.T) {
		got, err := FindCompatibleRef(build(ref("2.0.0", "a")), datastore.AddressRef{Address: "a"}, sel)
		require.NoError(t, err)
		require.Equal(t, typ, got.Type)
		require.Equal(t, "2.0.0", got.Version.String())
	})

	t.Run("an address and qualifier resolve to the pool, not the token", func(t *testing.T) {
		pool, mint := ref("1.6.0", "a"), ref("2.0.0", "b")
		pool.Qualifier, mint.Qualifier = "USDX", "USDX"
		mint.Type = "SPLTokens"
		got, err := FindCompatibleRef(build(pool, mint), datastore.AddressRef{Address: "a", Qualifier: "USDX"}, sel)
		require.NoError(t, err)
		require.Equal(t, typ, got.Type, "the address rules out the token mint")
		require.Equal(t, "a", got.Address)
	})

	t.Run("a qualifier-only query matches nothing", func(t *testing.T) {
		// The qualifier is shared by a token and its pool instance, so it cannot pin the contract kind.
		pool, mint := ref("1.6.0", "a"), ref("2.0.0", "b")
		pool.Qualifier, mint.Qualifier = "USDX", "USDX"
		mint.Type = "SPLTokens"
		_, err := FindCompatibleRef(build(pool, mint), datastore.AddressRef{Qualifier: "USDX"}, sel)
		require.ErrorIs(t, err, ErrAddressRefNotFound)
	})

	t.Run("a type in the query is still enforced", func(t *testing.T) {
		_, err := FindCompatibleRef(build(ref("2.0.0", "a")), datastore.AddressRef{Address: "a", Type: "Other"}, sel)
		require.ErrorIs(t, err, ErrAddressRefNotFound)
	})

	t.Run("a query with no type, address or qualifier matches nothing", func(t *testing.T) {
		_, err := FindCompatibleRef(build(ref("2.0.0", "a")), datastore.AddressRef{}, sel)
		require.ErrorIs(t, err, ErrAddressRefNotFound)
	})
}

func TestPoolRefByQualifierAcrossVersions(t *testing.T) {
	const sel = uint64(16423721717087811551)
	add := func(ds *datastore.MemoryDataStore, version, address string) {
		require.NoError(t, ds.Addresses().Add(datastore.AddressRef{
			ChainSelector: sel, Type: "BurnMintTokenPool", Qualifier: "q", Version: semver.MustParse(version), Address: address,
		}))
	}
	same := datastore.NewMemoryDataStore()
	add(same, "2.0.0", "a")
	add(same, "2.0.1", "a")
	got, err := PoolRefByQualifier(same.Seal(), sel, "BurnMintTokenPool", "q")
	require.NoError(t, err)
	require.Equal(t, "2.0.1", got.Version.String())

	diff := datastore.NewMemoryDataStore()
	add(diff, "2.0.0", "a")
	add(diff, "2.0.1", "b")
	_, err = PoolRefByQualifier(diff.Seal(), sel, "BurnMintTokenPool", "q")
	require.ErrorContains(t, err, "ambiguous")
}

// One program address can be registered under several types: on prod_testnet the CCTP pool program is
// also a CCTPVerifier. An address-only pool lookup must resolve to the pool, while the generic resolver
// keeps its behaviour for tokens that legitimately share an address (USDC as SPLTokens and USDCToken).
func TestFindCompatiblePoolRef(t *testing.T) {
	const sel = uint64(16423721717087811551)
	const addr = "CCiTPESGEevd7TBU8EGBKrcxuRq7jx3YtW6tPidnscaZ"
	const usdc = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"

	build := func(refs ...datastore.AddressRef) datastore.DataStore {
		ds := datastore.NewMemoryDataStore()
		for _, r := range refs {
			require.NoError(t, ds.Addresses().Add(r))
		}
		return ds.Seal()
	}
	ref := func(contractType, version, address string) datastore.AddressRef {
		return datastore.AddressRef{
			ChainSelector: sel,
			Type:          datastore.ContractType(contractType),
			Version:       semver.MustParse(version),
			Address:       address,
		}
	}

	t.Run("address only resolves the pool, not the verifier sharing its address", func(t *testing.T) {
		ds := build(
			ref("CCTPTokenPool", "2.0.0", addr),
			ref("CCTPVerifier", "2.0.0", addr),
		)
		got, err := FindCompatiblePoolRef(ds, datastore.AddressRef{Address: addr}, sel)
		require.NoError(t, err)
		require.Equal(t, "CCTPTokenPool", got.Type.String())
	})

	t.Run("explicit type is resolved unchanged", func(t *testing.T) {
		ds := build(
			ref("CCTPTokenPool", "2.0.0", addr),
			ref("CCTPVerifier", "2.0.0", addr),
		)
		got, err := FindCompatiblePoolRef(ds, datastore.AddressRef{Type: "CCTPVerifier", Address: addr}, sel)
		require.NoError(t, err)
		require.Equal(t, "CCTPVerifier", got.Type.String())
	})

	t.Run("address with no pool type at all is not found", func(t *testing.T) {
		ds := build(ref("CCTPVerifier", "2.0.0", addr))
		_, err := FindCompatiblePoolRef(ds, datastore.AddressRef{Address: addr}, sel)
		require.ErrorIs(t, err, ErrAddressRefNotFound)
	})

	t.Run("generic resolver still accepts a token registered under two types", func(t *testing.T) {
		ds := build(
			ref("SPLTokens", "1.6.0", usdc),
			ref("USDCToken", "1.6.0", usdc),
		)
		got, err := FindCompatibleRef(ds, datastore.AddressRef{Address: usdc}, sel)
		require.NoError(t, err)
		require.Equal(t, usdc, got.Address)
	})

	t.Run("pool types are recognised, others are not", func(t *testing.T) {
		for _, poolType := range []string{"BurnMintTokenPool", "LockReleaseTokenPool", "CCTPTokenPool", "LombardTokenPool"} {
			require.True(t, IsTokenPoolContractType(datastore.ContractType(poolType)), poolType)
		}
		for _, otherType := range []string{"CCTPVerifier", "SPLTokens", "Router", "TokenPoolProgram"} {
			require.False(t, IsTokenPoolContractType(datastore.ContractType(otherType)), otherType)
		}
	})
}
