//go:build !iroh

package worker

import (
	"context"
	"errors"
	"net"
)

var errTransport = errors.New("build the Iroh transport with make build")

func validateRoute() error                   { return errTransport }
func dial(context.Context) (net.Conn, error) { return nil, errTransport }
