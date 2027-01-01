package portal

import (
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"log/slog"
	"os"
	"sync"
	"time"
)

// certificate is the certificate in use. A change of the files is noticed at a handshake. While
// the new files cannot be used, as in the middle of being replaced, the old certificate stays.
type certificate struct {
	cert, key string
	log       *slog.Logger
	now       func() time.Time

	mu     sync.Mutex
	used   *tls.Certificate
	seen   [32]byte // the files last tried
	told   bool     // the log says that they cannot be used
	looked time.Time
}

const lookEvery = 5 * time.Second

func (c *certificate) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.looked.IsZero() || now.Sub(c.looked) >= lookEvery || now.Before(c.looked) {
		c.looked = now
		// their contents, because a replaced file can have the size and time of the old one
		cert, err1 := os.ReadFile(c.cert)
		key, err2 := os.ReadFile(c.key)
		err := errors.Join(err1, err2)
		seen := sha256.Sum256(append(append(cert, 0), key...))
		if c.used == nil || seen != c.seen {
			var pair tls.Certificate
			if err == nil {
				pair, err = tls.X509KeyPair(cert, key)
			}
			if err == nil {
				c.used = &pair
				c.log.Info("certificate loaded", "until", pair.Leaf.NotAfter.UTC().Format(time.DateOnly))
			} else if !c.told || seen != c.seen { // once for each state of the files
				c.log.Error("the certificate cannot be used; the user ocportal must be able to read it and the key", "error", err.Error(), "old one still in use", c.used != nil)
			}
			c.seen, c.told = seen, err != nil
		}
	}
	if c.used == nil {
		return nil, errors.New("there is no certificate")
	}
	return c.used, nil
}
