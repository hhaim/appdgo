package appdgo

import "context"

func registerFixtureApp(r *Runtime, ctx context.Context, spec AppSpec) error {
	if spec.Recreate != nil {
		return r.RegisterApp(ctx, spec)
	}
	return r.RegisterAppFactory(ctx, func() (AppSpec, error) { return spec, nil })
}
