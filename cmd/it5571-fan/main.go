// SPDX-License-Identifier: GPL-2.0-only

// Command it5571-fan monitors and controls ITE Super I/O EC fans via
// /dev/port I2EC.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"it5571-fan/internal/fanctl"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	code := fanctl.Run(ctx, os.Args[1:], fanctl.Deps{})
	stop()
	os.Exit(code)
}
