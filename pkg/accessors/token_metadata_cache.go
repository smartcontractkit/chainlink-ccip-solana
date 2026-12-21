package accessors

import (
	"sync"

	"github.com/gagliardetto/solana-go"
)

// TokenMetadataCache holds token decimals keyed by mint. Mint decimals never
// change, so each is read once. The Fee Quoter reader and writer share one.
type TokenMetadataCache struct {
	mu       sync.Mutex
	decimals map[solana.PublicKey]uint8
}

func NewTokenMetadataCache() *TokenMetadataCache {
	return &TokenMetadataCache{decimals: make(map[solana.PublicKey]uint8)}
}

func (c *TokenMetadataCache) getDecimals(mint solana.PublicKey) (uint8, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.decimals[mint]
	return v, ok
}

func (c *TokenMetadataCache) setDecimals(mint solana.PublicKey, v uint8) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.decimals[mint] = v
}
