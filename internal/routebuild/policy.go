package routebuild

import "github.com/yardbirdsax/twisty/internal/hostedauth"

// hostedPolicy is the access rule for every mux pattern, applied in hosted
// mode. A route missing here is denied, and the coverage test fails.
var hostedPolicy = hostedauth.Policy{
	"/":                     hostedauth.RuleSession,
	"/api/route-leg":        hostedauth.RuleSession,
	"/api/score":            hostedauth.RuleSession,
	"/api/score/viewport":   hostedauth.RuleSession,
	"/api/export":           hostedauth.RuleSession,
	"/api/segments":         hostedauth.RuleSession,
	"/api/segments/stream":  hostedauth.RuleSession,
	"/api/road-segments":    hostedauth.RuleSession,
	"/api/tiles":            hostedauth.RuleSession,
	"/api/geocode":          hostedauth.RuleSession,
	"/api/reverse-geocode":  hostedauth.RuleSession,
	"/api/refresh-viewport": hostedauth.RuleOperator,
	"/api/health":           hostedauth.RulePrivate,
	"/api/debug/tiles":      hostedauth.RulePrivate,
}.Merge(hostedauth.AuthRoutes)
