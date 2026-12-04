package adminapi

import (
	"context"

	"github.com/bropines/rdpanel/internal/runtimecfg"
	"github.com/bropines/rdpanel/internal/store"
)

// rt resolves the runtime settings (panel setting, else the configuration).
func (d Deps) rt() *runtimecfg.Runtime {
	if d.Runtime != nil {
		return d.Runtime
	}
	var st *store.Settings
	if d.Store != nil {
		st = d.Store.Settings
	}
	return runtimecfg.New(st, d.Config, d.AEAD)
}

// clientDownloads returns the installer service while client downloads are
// on (pinned to the configured release), else nil.
func clientDownloads(ctx context.Context, d Deps) ClientDownloads {
	if d.Clients == nil {
		return nil
	}
	on, version := d.rt().ClientDownloads(ctx)
	if !on {
		return nil
	}
	if v, ok := d.Clients.(interface{ SetVersion(string) }); ok {
		v.SetVersion(version)
	}
	return d.Clients
}

// webClientAllowed reports whether user may use the browser client.
func webClientAllowed(ctx context.Context, d Deps, user *store.User) bool {
	if d.Config == nil {
		return true
	}
	return d.rt().WebClientAllowed(ctx, user != nil && user.IsAdmin())
}
