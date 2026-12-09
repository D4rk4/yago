package yagonode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
)

type boundHTTPServer struct {
	namedServer
	listener net.Listener
}

var (
	bindHTTPListener = func(server *http.Server) (net.Listener, error) {
		return net.Listen("tcp", server.Addr)
	}
	serveHTTPListener = func(server *http.Server, listener net.Listener) error {
		return server.Serve(listener)
	}
)

func bindHTTPServers(servers []namedServer) ([]boundHTTPServer, error) {
	bound := make([]boundHTTPServer, 0, len(servers))
	for _, server := range servers {
		listener, err := bindHTTPListener(server.server)
		if err != nil {
			return nil, errors.Join(
				fmt.Errorf("bind %s: %w", server.name, err),
				closeBoundHTTPServers(bound),
			)
		}
		bound = append(bound, boundHTTPServer{namedServer: server, listener: listener})
	}

	return bound, nil
}

func serveBoundHTTPServers(ctx context.Context, servers []boundHTTPServer) <-chan error {
	serveListener := serveHTTPListener
	errs := make(chan error, len(servers))
	for _, binding := range servers {
		go func(binding boundHTTPServer) {
			slog.InfoContext(
				ctx,
				"serving",
				slog.String("service", binding.name),
				slog.String("addr", binding.listener.Addr().String()),
			)
			err := serveListener(binding.server, binding.listener)
			_ = binding.listener.Close()
			errs <- err
		}(binding)
	}

	return errs
}

func closeBoundHTTPServers(servers []boundHTTPServer) error {
	failures := make([]error, 0, len(servers))
	for _, server := range servers {
		if err := server.listener.Close(); err != nil {
			failures = append(failures, fmt.Errorf("close %s listener: %w", server.name, err))
		}
	}

	return errors.Join(failures...)
}
