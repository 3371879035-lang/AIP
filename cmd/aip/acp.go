package main

import (
	"context"
	"fmt"
	"io"

	"reasonix/internal/aip/product"
	acptransport "reasonix/internal/aip/transport/acp"
)

func runACP(ctx context.Context, arguments []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := newFlagSet("aip acp", stderr)
	runtimeOptions := registerProductRuntimeFlags(flags)
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "aip acp accepts flags only")
		return 2
	}
	err := acptransport.Serve(ctx, stdin, stdout, acptransport.Options{
		Version: version,
		Factory: func(factoryCtx context.Context, request acptransport.SessionRequest) (acptransport.Session, error) {
			var session *product.Session
			session, err := runtimeOptions.forSession(request.Workspace, request.ConversationID).open(factoryCtx)
			if err != nil {
				return nil, err
			}
			return session, nil
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "AIP ACP: %v\n", err)
		return 1
	}
	return 0
}
