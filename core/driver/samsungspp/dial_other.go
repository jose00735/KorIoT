//go:build !windows && !(linux && !386)

package samsungspp

import (
	"context"
	"io"
)

func nativeDial(ctx context.Context, mac string, channel int) (io.ReadWriteCloser, error) {
	return nil, ErrNoBluetooth
}

func nativePaired(ctx context.Context) ([]Paired, error) { return nil, ErrNoBluetooth }
