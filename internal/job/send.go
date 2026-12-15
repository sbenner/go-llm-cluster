package job

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"trpc.group/trpc-go/trpc-a2a-go/client"
	"trpc.group/trpc-go/trpc-a2a-go/protocol"
)

func Client(endpoint string) (*client.A2AClient, error) {
	return client.NewA2AClient(endpoint, client.WithHTTPClient(&http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}))
}

// Send retries once if dialing failed before any request could reach the peer.
func Send(ctx context.Context, peer *client.A2AClient, message protocol.Message) (*protocol.MessageResult, error) {
	params := protocol.SendMessageParams{RPCID: message.MessageID, Message: message}
	result, err := peer.SendMessage(ctx, params)
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "dial" || ctx.Err() != nil {
		return result, err
	}
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return peer.SendMessage(ctx, params)
	}
}
