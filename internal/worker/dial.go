//go:build iroh

// Iroh socket-pair adapter adapted from friendlyventures/pepper-rss (MIT).
package worker

/*
#cgo !parcel_musl LDFLAGS: -L${SRCDIR}/../../transport/target/release
#cgo linux,amd64,parcel_musl LDFLAGS: -L${SRCDIR}/../../transport/target/x86_64-unknown-linux-musl/release
#cgo darwin LDFLAGS: -lparcel_iroh -framework Security -framework SystemConfiguration -framework CoreFoundation -liconv
#cgo linux LDFLAGS: -lparcel_iroh -lm -ldl -lpthread -lrt -lutil
#include <stdbool.h>
bool parcel_valid_route(void);
int parcel_dial(void);
*/
import "C"

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"time"
)

func validateRoute() error {
	if !bool(C.parcel_valid_route()) {
		return errors.New("invalid PEPPER_NODE_ID or PEPPER_RELAY_URLS")
	}
	return nil
}

func dial(ctx context.Context) (net.Conn, error) {
	fd := C.parcel_dial()
	if fd < 0 {
		return nil, errOffline
	}
	f := os.NewFile(uintptr(fd), "iroh")
	c, err := net.FileConn(f)
	f.Close()
	if err != nil {
		return nil, errOffline
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	c.SetReadDeadline(time.Now().Add(35 * time.Second))
	var status [1]byte
	if _, err := io.ReadFull(c, status[:]); err != nil {
		c.Close()
		return nil, errOffline
	}
	if status[0] != 1 {
		c.Close()
		return nil, errors.New("unexpected Iroh peer or protocol")
	}
	c.SetReadDeadline(time.Time{})
	return c, nil
}
