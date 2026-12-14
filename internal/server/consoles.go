package server

import (
	"context"

	"github.com/HosHaggag/rubban/internal/apierr"
)

// The RabbitMQ routes open a management console through a port forward, which now lives in
// internal/features/forwards. The core cannot import a feature, so the forwards package hands its
// opener over from init(). This file goes away when rabbitmq moves next to forwards (SPLIT.md, step 5).

// EmbeddedConsole describes a console to open behind a port forward to a service.
type EmbeddedConsole struct {
	Context, Namespace, Service string
	RemotePort                  int
	Scheme                      string
	Credentials                 func(ctx context.Context) (any, error)
}

var consoleOpener func(b *Backend, ctx context.Context, c EmbeddedConsole) (any, error)

// RegisterConsoleOpener is called once, from the forwards package's init().
func RegisterConsoleOpener(open func(b *Backend, ctx context.Context, c EmbeddedConsole) (any, error)) {
	consoleOpener = open
}

func (b *Backend) openEmbeddedConsole(ctx context.Context, c EmbeddedConsole) (any, error) {
	if consoleOpener == nil {
		return nil, apierr.New("Port forwards are not part of this build", 501)
	}
	return consoleOpener(b, ctx, c)
}
