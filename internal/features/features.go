// Package features links every feature package into the binary. Each feature registers its
// routes from its own init() with server.RegisterRoutes; nothing else imports them, so this
// package does, for the side effect. cmd/rubban and internal/app import it next to
// internal/server. A test that drives feature routes or streams from outside internal/server imports
// it too.
package features

import (
	_ "github.com/HosHaggag/rubban/internal/features/accesscheck"
	_ "github.com/HosHaggag/rubban/internal/features/addons"
	_ "github.com/HosHaggag/rubban/internal/features/argocd"
	_ "github.com/HosHaggag/rubban/internal/features/compare"
	_ "github.com/HosHaggag/rubban/internal/features/extras"
	_ "github.com/HosHaggag/rubban/internal/features/forwards"
	_ "github.com/HosHaggag/rubban/internal/features/helm"
	_ "github.com/HosHaggag/rubban/internal/features/logs"
	_ "github.com/HosHaggag/rubban/internal/features/prometheus"
	_ "github.com/HosHaggag/rubban/internal/features/rabbitmq"
	_ "github.com/HosHaggag/rubban/internal/features/search"
	_ "github.com/HosHaggag/rubban/internal/features/snapshot"
	_ "github.com/HosHaggag/rubban/internal/features/terminal"
	_ "github.com/HosHaggag/rubban/internal/features/timeline"
	_ "github.com/HosHaggag/rubban/internal/features/volumes"
)
