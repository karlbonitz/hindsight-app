package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// StatsLink is an account's private stats page on the Hindsight website. The addon (/hs stats) and
// the server work out the same link from the addon's key and the link's generation (/hs newlink
// raises it); the key itself never leaves this computer except to the server, which keeps only a
// hash of it. The page opens once the server has seen the key with an upload.
func StatsLink(base, key string, gen int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("hindsight-stats|%s|%d", key, gen)))
	return strings.TrimRight(base, "/") + "/me/" + hex.EncodeToString(sum[:])[:32]
}
