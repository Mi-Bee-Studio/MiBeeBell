package auth

import "context"

// Principal is the auditable caller identity (#132 RBAC extension seam).
// v0.3 is single-admin so every authenticated request resolves to
// {Name:"admin", Scope:"full"}; CLI/MCP callers may attach an actor label.
// Future lightweight RBAC can populate Name/Scope from a real identity
// without changing handler signatures (all handlers already take context).
type Principal struct {
	Name  string
	Scope string
}

// AdminPrincipal is the default single-admin identity.
func AdminPrincipal() Principal { return Principal{Name: "admin", Scope: "full"} }

type principalKey struct{}

// WithPrincipal attaches p to ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// FromContext returns the request principal, defaulting to single-admin full.
func FromContext(ctx context.Context) Principal {
	if p, ok := ctx.Value(principalKey{}).(Principal); ok && p.Name != "" {
		if p.Scope == "" {
			p.Scope = "full"
		}
		return p
	}
	return AdminPrincipal()
}
