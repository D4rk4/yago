package yagoegress

import (
	"context"
	"net"
	"time"
)

func PreferIPv4Within(budget time.Duration, resolve HostResolver, dial DialContext) DialContext {
	boundedDial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if err := ctx.Err(); err != nil {
			return nil, &net.OpError{Op: "dial", Net: network, Err: err}
		}
		conn, err := dial(ctx, network, address)
		if err != nil && ctx.Err() != nil {
			return nil, &net.OpError{Op: "dial", Net: network, Err: ctx.Err()}
		}
		return conn, err
	}
	orderedDial := preferIPv4(resolve, boundedDial, true)
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		if err := ctx.Err(); err != nil {
			return nil, &net.OpError{Op: "dial", Net: network, Err: err}
		}
		return orderedDial(ctx, network, address)
	}
}

func dialIPv4FirstAddress(
	ctx context.Context,
	network, address string,
	remainingAddresses int,
	dial DialContext,
) (net.Conn, error) {
	if remainingAddresses == 1 {
		return dial(ctx, network, address)
	}

	deadline, _ := ctx.Deadline()
	remaining := time.Until(deadline)
	allocation := remaining / time.Duration(remainingAddresses)
	const minimum = 2 * time.Second
	if allocation < minimum {
		allocation = min(remaining, minimum)
	}
	attempt, cancel := context.WithTimeout(ctx, allocation)
	defer cancel()
	return dial(attempt, network, address)
}
