package proc

import "context"

type accessTokenKey struct{}

// WithAccessToken supplies a borrowed primary token to subprocesses created by
// this tool call. It never impersonates the Provider or product-state owner.
func WithAccessToken(ctx context.Context, token uintptr) context.Context {
	return context.WithValue(ctx, accessTokenKey{}, token)
}

func AccessToken(ctx context.Context) uintptr {
	token, _ := ctx.Value(accessTokenKey{}).(uintptr)
	return token
}
