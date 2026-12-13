package recall

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// newRoundID returns a random 128-bit hex id for one recall round, so the
// answers of a round can be queried back later. If the system random source
// fails it falls back to a time-based id; callers only rely on it being
// non-empty and unique per round.
func newRoundID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("r%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
