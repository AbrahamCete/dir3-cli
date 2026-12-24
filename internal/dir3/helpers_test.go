package dir3

import (
	"context"
	"testing"
	"time"

	"github.com/AbrahamCete/dir3-cli/internal/dir3test"
)

func newTestClient(t *testing.T) (*Client, *dir3test.Server) {
	t.Helper()
	srv := dir3test.New(t)
	now := func() time.Time { return dir3test.Modified.Add(24 * time.Hour) }
	return NewClient(WithBaseURL(srv.URL), WithRetryDelay(0), WithNowFunc(now)), srv
}

func codes(ws []Warning) map[string]bool {
	out := map[string]bool{}
	for _, w := range ws {
		out[w.Code] = true
	}
	return out
}

func text(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// indexErr makes a single request, for the downloads page.
func indexErr(c *Client) error {
	_, err := c.Datasets(context.Background(), DatasetsQuery{})
	return err
}
