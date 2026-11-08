package appdgo_test

import (
	"appdgo"
	"context"
)

func registerFixtureApp(r *appdgo.Runtime, ctx context.Context, spec appdgo.AppSpec) error {
	if spec.Recreate != nil {
		return r.RegisterApp(ctx, spec)
	}
	return r.RegisterAppFactory(ctx, func() (appdgo.AppSpec, error) { return spec, nil })
}
