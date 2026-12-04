package ai

import "context"

// Chain tries providers in order while the error is Retryable.
type Chain struct {
	providers []Chat
}

// NewChain builds a Chain over providers, tried in the given order.
func NewChain(providers ...Chat) *Chain {
	return &Chain{providers: providers}
}

// Complete returns the first success, stops at the first non-retryable error,
// and otherwise returns the last error seen.
func (c *Chain) Complete(ctx context.Context, req Request) (Response, error) {
	if len(c.providers) == 0 {
		return Response{}, ErrNotConfigured
	}
	var lastErr error
	for _, p := range c.providers {
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		resp, err := p.Complete(ctx, req)
		if err == nil {
			return resp, nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Response{}, ctxErr
		}
		lastErr = err
		if !Retryable(err) {
			return Response{}, err
		}
	}
	return Response{}, lastErr
}
