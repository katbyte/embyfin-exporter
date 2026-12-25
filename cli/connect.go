package cli

import (
	"errors"
	"fmt"

	"github.com/katbyte/embyfin-exporter/lib/mediaserver"
	"github.com/katbyte/embyfin-exporter/lib/poll"
	"github.com/katbyte/pandorest/client"
)

// connect makes the client that asks one server its questions: embyfin-mcp's, which speaks to either kind. A server on plain http is refused unless
// plainHTTP allows it or it is on this machine, and the refusal names the setting that allows it.
func connect(kind, server, token string, plainHTTP bool, detail mediaserver.Detail) (poll.Server, error) {
	var opts []client.Option
	if plainHTTP {
		opts = append(opts, client.WithPlainHTTP())
	}

	s, err := mediaserver.Connect(kind, server, token, detail, opts...)
	if errors.Is(err, client.ErrPlainHTTP) {
		return nil, fmt.Errorf("%w, or allow plain http with --allow-http / %s", err, envNames["allow-http"])
	}
	if err != nil {
		return nil, err
	}

	return s, nil
}
