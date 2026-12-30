package ctl

import "context"

type restrictionKey struct{}

// WithRestriction marks ctx as belonging to a caller who may use the
// controller but must not decide which programs it runs (a member of the
// install --group group: the service runs as root). refusal is the error such
// an attempt fails with. A nil refusal leaves ctx unchanged.
func WithRestriction(ctx context.Context, refusal error) context.Context {
	if refusal == nil {
		return ctx
	}
	return context.WithValue(ctx, restrictionKey{}, refusal)
}

// Restriction returns the refusal set by WithRestriction, or nil when the
// caller is not restricted (in particular: every caller in the same process,
// who has the process's own rights anyway).
func Restriction(ctx context.Context) error {
	err, _ := ctx.Value(restrictionKey{}).(error)
	return err
}
